use std::path::PathBuf;
use std::time::Duration;

use clap::Parser;
use gpui_kit::{AppContext, Bounds, TitlebarOptions, WindowBounds, WindowOptions, px, size};
use spanmd_app::actions::register_keybindings;
use spanmd_app::app_view::{AutomationCommand, SpanMdApp};
use spanmd_automation::{AutomationRegistry, ENV_AUTOMATION_SOCK, spawn_automation_server};
use spanmd_fs::local_fs;
use tracing::{error, info};

#[derive(Debug, Parser)]
#[command(
    name = "spanmd",
    version,
    about = "SpanMD — Native GPU-accelerated Markdown viewer & editor"
)]
struct Cli {
    /// Optional local IPC socket/pipe endpoint for `spmdctl` automation introspection.
    #[arg(long = "automation-sock", env = ENV_AUTOMATION_SOCK)]
    automation_sock: Option<String>,

    /// Optional Markdown file or workspace directory to open on startup.
    path: Option<PathBuf>,
}

fn main() {
    tracing_subscriber::fmt()
        .with_env_filter(
            tracing_subscriber::EnvFilter::try_from_default_env()
                .unwrap_or_else(|_| tracing_subscriber::EnvFilter::new("info")),
        )
        .init();

    let cli = Cli::parse();
    let automation = AutomationRegistry::new();
    let (cmd_tx, cmd_rx) = smol::channel::unbounded::<AutomationCommand>();

    let dispatcher_tx = cmd_tx.clone();
    automation.set_action_dispatcher(move |action: &str| {
        let (reply_tx, reply_rx) = smol::channel::bounded(1);
        dispatcher_tx
            .try_send(AutomationCommand {
                action: action.to_string(),
                reply: reply_tx,
            })
            .map_err(|e| format!("failed to enqueue UI action '{action}': {e}"))?;

        smol::block_on(async move {
            let timeout = async {
                smol::Timer::after(Duration::from_secs(5)).await;
                Err::<Result<serde_json::Value, String>, ()>(())
            };
            let recv = async {
                match reply_rx.recv().await {
                    Ok(res) => Ok(res),
                    Err(_) => Ok(Err("UI closed before replying to action".to_string())),
                }
            };
            match futures_lite::future::or(recv, timeout).await {
                Ok(res) => res,
                Err(()) => Err(format!("timed out waiting for UI action '{action}'")),
            }
        })
    });

    let _automation_server = if let Some(endpoint) = cli.automation_sock.clone() {
        match spawn_automation_server(&endpoint, automation.clone()) {
            Ok(handle) => {
                info!("SpanMD automation IPC listening on {}", handle.endpoint());
                Some(handle)
            }
            Err(err) => {
                error!("Failed to start automation IPC on '{endpoint}': {err}");
                std::process::exit(1);
            }
        }
    } else {
        None
    };

    let initial_path = cli.path;

    gpui_kit::application().run(move |cx| {
        gpui_kit::init(cx);
        register_keybindings(cx);

        let window_bounds = WindowBounds::Windowed(Bounds::centered(
            None,
            size(px(1280.0), px(820.0)),
            cx,
        ));

        let options = WindowOptions {
            window_bounds: Some(window_bounds),
            titlebar: Some(TitlebarOptions {
                title: Some("Welcome.md [Read] - SpanMD".into()),
                ..TitlebarOptions::default()
            }),
            focus: true,
            show: true,
            // Native Wayland app_id / Hyprland class (Invariant I1)
            app_id: Some("spanmd".to_string()),
            // Avoid throttling hidden background workspaces during headless verification
            inactive_frame_interval: None,
            ..WindowOptions::default()
        };

        let fs = local_fs();
        let reg = automation.clone();

        if let Err(err) = gpui_kit::open_window(options, cx, move |window, cx| {
            cx.new(|cx| SpanMdApp::new(fs, reg, initial_path, Some(cmd_rx), window, cx))
        }) {
            error!("Failed to open SpanMD window: {err}");
            cx.quit();
        }
    });
}
