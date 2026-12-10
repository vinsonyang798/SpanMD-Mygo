//! `spmdctl` — SpanMD headless automation & introspection CLI.

use std::process::ExitCode;

use clap::{Parser, Subcommand};
use spanmd_automation::{
    AutomationRequest, AutomationResponse, ENV_AUTOMATION_SOCK, send_request,
};

#[derive(Debug, Parser)]
#[command(
    name = "spmdctl",
    version,
    about = "SpanMD headless automation & introspection CLI"
)]
struct Cli {
    /// Local socket path (Unix) or named pipe identifier (Windows).
    #[arg(long, env = ENV_AUTOMATION_SOCK, global = true, value_name = "ENDPOINT")]
    sock: Option<String>,

    #[command(subcommand)]
    command: Command,
}

#[derive(Debug, Subcommand)]
enum Command {
    /// Check connectivity with a running SpanMD automation server.
    Ping,
    /// Fetch the current AppStateSnapshot as JSON.
    State,
    /// Query all committed element bounds, or a single element by SemanticId.
    Bounds {
        /// Optional SemanticId (e.g. `editor.canvas`). Omit to list all elements.
        semantic_id: Option<String>,
    },
    /// Dispatch a named GPUI action (e.g. `window.force_repaint`).
    Action {
        /// Action identifier to dispatch.
        name: String,
    },
}

fn build_request(command: Command) -> AutomationRequest {
    match command {
        Command::Ping => AutomationRequest::Ping,
        Command::State => AutomationRequest::GetState,
        Command::Bounds {
            semantic_id: Some(semantic_id),
        } => AutomationRequest::GetBounds { semantic_id },
        Command::Bounds { semantic_id: None } => AutomationRequest::ListBounds,
        Command::Action { name } => AutomationRequest::DispatchAction { action: name },
    }
}

fn run(cli: Cli) -> Result<String, String> {
    let sock = cli.sock.filter(|s| !s.trim().is_empty()).ok_or_else(|| {
        format!("missing socket endpoint: pass `--sock <endpoint>` or set `{ENV_AUTOMATION_SOCK}`")
    })?;

    let request = build_request(cli.command);
    let response = send_request(&sock, &request).map_err(|err| err.to_string())?;

    match response {
        AutomationResponse::Ok { data } => {
            serde_json::to_string_pretty(&data).map_err(|err| format!("failed to format JSON: {err}"))
        }
        AutomationResponse::Error { message } => Err(message),
    }
}

fn main() -> ExitCode {
    let cli = Cli::parse();
    match run(cli) {
        Ok(output) => {
            println!("{output}");
            ExitCode::SUCCESS
        }
        Err(message) => {
            eprintln!("error: {message}");
            ExitCode::FAILURE
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use spanmd_automation::{
        AutomationRegistry, LogicalBounds, actions, semantic_ids, spawn_automation_server,
    };

    #[test]
    fn cli_parses_sock_before_and_after_subcommand() {
        let c1 = Cli::try_parse_from(["spmdctl", "--sock", "/tmp/a.sock", "ping"]).unwrap();
        assert_eq!(c1.sock.as_deref(), Some("/tmp/a.sock"));
        assert!(matches!(c1.command, Command::Ping));

        let c2 = Cli::try_parse_from([
            "spmdctl",
            "bounds",
            "editor.canvas",
            "--sock",
            "/tmp/a.sock",
        ])
        .unwrap();
        assert_eq!(c2.sock.as_deref(), Some("/tmp/a.sock"));
        assert_eq!(
            build_request(c2.command),
            AutomationRequest::GetBounds {
                semantic_id: "editor.canvas".to_string()
            }
        );

        let c3 = Cli::try_parse_from(["spmdctl", "--sock", "/tmp/a.sock", "bounds"]).unwrap();
        assert_eq!(build_request(c3.command), AutomationRequest::ListBounds);

        let c4 = Cli::try_parse_from([
            "spmdctl",
            "--sock",
            "/tmp/a.sock",
            "action",
            "window.force_repaint",
        ])
        .unwrap();
        assert_eq!(
            build_request(c4.command),
            AutomationRequest::DispatchAction {
                action: "window.force_repaint".to_string()
            }
        );
    }

    #[test]
    fn cli_run_end_to_end_against_live_server() {
        let tmp = tempfile::tempdir().unwrap();
        let sock = tmp.path().join("spmdctl-e2e.sock");
        let endpoint = sock.to_string_lossy().to_string();

        let registry = AutomationRegistry::new();
        registry.update_state(|s| {
            s.window_title = "notes.md [Read] - SpanMD".to_string();
            s.line_ending = "CRLF".to_string();
        });
        registry.begin_frame();
        registry.record_bounds(
            semantic_ids::EDITOR_CANVAS,
            "document",
            LogicalBounds::new(10.0, 20.0, 640.0, 480.0),
        );
        registry.commit_frame();
        registry.set_action_dispatcher(|action| {
            if action == actions::WINDOW_FORCE_REPAINT {
                Ok(serde_json::json!({ "ok": true }))
            } else {
                Err(format!("unsupported: {action}"))
            }
        });

        let server = spawn_automation_server(&endpoint, registry).unwrap();

        let state_out = run(Cli::try_parse_from(["spmdctl", "--sock", &endpoint, "state"]).unwrap())
            .unwrap();
        let state_json: serde_json::Value = serde_json::from_str(&state_out).unwrap();
        assert_eq!(state_json["line_ending"], "CRLF");
        assert_eq!(state_json["window_title"], "notes.md [Read] - SpanMD");

        let bounds_out = run(Cli::try_parse_from([
            "spmdctl",
            "--sock",
            &endpoint,
            "bounds",
            "editor.canvas",
        ])
        .unwrap())
        .unwrap();
        let bounds_json: serde_json::Value = serde_json::from_str(&bounds_out).unwrap();
        assert_eq!(bounds_json["bounds"]["width"], 640.0);

        let missing_err = run(Cli::try_parse_from([
            "spmdctl",
            "--sock",
            &endpoint,
            "bounds",
            "missing.id",
        ])
        .unwrap())
        .unwrap_err();
        assert!(missing_err.contains("missing.id"));

        let action_out = run(Cli::try_parse_from([
            "spmdctl",
            "--sock",
            &endpoint,
            "action",
            "window.force_repaint",
        ])
        .unwrap())
        .unwrap();
        assert!(action_out.contains("\"ok\": true"));

        let bad_action = run(Cli::try_parse_from([
            "spmdctl",
            "--sock",
            &endpoint,
            "action",
            "nope",
        ])
        .unwrap())
        .unwrap_err();
        assert!(bad_action.contains("nope"));

        server.shutdown();
    }
}
