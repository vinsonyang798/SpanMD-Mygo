package ui

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/riff"
	"golang.org/x/image/webp"

	spanfs "spanmd/internal/fs"
)

const (
	MaxImageFileBytes = spanfs.DefaultMaxBinaryBytes
	maxImageDimension = 16384
	maxImagePixels    = 40_000_000
)

var (
	fccWEBP = riff.FourCC{'W', 'E', 'B', 'P'}
	fccVP8X = riff.FourCC{'V', 'P', '8', 'X'}
	fccANMF = riff.FourCC{'A', 'N', 'M', 'F'}
	fccALPH = riff.FourCC{'A', 'L', 'P', 'H'}
	fccVP8  = riff.FourCC{'V', 'P', '8', ' '}
	fccVP8L = riff.FourCC{'V', 'P', '8', 'L'}
)

func validateImageConfig(cfg image.Config) error {
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return fmt.Errorf("invalid image dimensions %dx%d", cfg.Width, cfg.Height)
	}
	if cfg.Width > maxImageDimension || cfg.Height > maxImageDimension {
		return fmt.Errorf("image dimensions %dx%d exceed max %d", cfg.Width, cfg.Height, maxImageDimension)
	}
	if uint64(cfg.Width)*uint64(cfg.Height) > maxImagePixels {
		return fmt.Errorf("image pixel count %dx%d exceeds max %d", cfg.Width, cfg.Height, maxImagePixels)
	}
	return nil
}

func decodeBoundedBitmap(data []byte) (ui.ImageSource, error) {
	if len(data) == 0 {
		return nil, errors.New("empty image payload")
	}
	if int64(len(data)) > MaxImageFileBytes {
		return nil, fmt.Errorf("image payload (%d bytes) exceeds max %d bytes", len(data), MaxImageFileBytes)
	}
	cfg, format, cfgErr := image.DecodeConfig(bytes.NewReader(data))
	if cfgErr == nil {
		if err := validateImageConfig(cfg); err != nil {
			return nil, err
		}
	}
	bmp, err := ui.DecodeBitmap(data)
	if err == nil {
		return bmp, nil
	}
	if format == "webp" || looksLikeRIFFWebP(data) {
		if frameImg, webpErr := decodeAnimatedWebPFirstFrame(data); webpErr == nil {
			b := frameImg.Bounds()
			if vErr := validateImageConfig(image.Config{Width: b.Dx(), Height: b.Dy()}); vErr != nil {
				return nil, vErr
			}
			return ui.NewBitmap(frameImg), nil
		}
	}
	return nil, err
}

func looksLikeRIFFWebP(data []byte) bool {
	return len(data) >= 12 &&
		data[0] == 'R' && data[1] == 'I' && data[2] == 'F' && data[3] == 'F' &&
		data[8] == 'W' && data[9] == 'E' && data[10] == 'B' && data[11] == 'P'
}

func readLE24(b []byte) int {
	return int(b[0]) | int(b[1])<<8 | int(b[2])<<16
}

func writeLE24(dst []byte, v int) {
	dst[0] = byte(v)
	dst[1] = byte(v >> 8)
	dst[2] = byte(v >> 16)
}

func decodeAnimatedWebPFirstFrame(data []byte) (image.Image, error) {
	formType, rdr, err := riff.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if formType != fccWEBP {
		return nil, errors.New("webp: invalid container")
	}

	var (
		hasCanvas bool
		canvasW   int
		canvasH   int
	)
	for {
		chunkID, chunkLen, chunkData, nextErr := rdr.Next()
		if nextErr != nil {
			return nil, nextErr
		}
		switch chunkID {
		case fccVP8X:
			if chunkLen != 10 {
				return nil, errors.New("webp: invalid VP8X chunk")
			}
			var buf [10]byte
			if _, err := io.ReadFull(chunkData, buf[:]); err != nil {
				return nil, err
			}
			canvasW = readLE24(buf[4:7]) + 1
			canvasH = readLE24(buf[7:10]) + 1
			if err := validateImageConfig(image.Config{Width: canvasW, Height: canvasH}); err != nil {
				return nil, err
			}
			hasCanvas = true
		case fccANMF:
			if !hasCanvas {
				return nil, errors.New("webp: animated frame missing VP8X canvas")
			}
			if chunkLen < 16 || int64(chunkLen) > MaxImageFileBytes {
				return nil, errors.New("webp: invalid ANMF chunk size")
			}
			var hdr [16]byte
			if _, err := io.ReadFull(chunkData, hdr[:]); err != nil {
				return nil, err
			}
			frameX := 2 * readLE24(hdr[0:3])
			frameY := 2 * readLE24(hdr[3:6])
			frameW := readLE24(hdr[6:9]) + 1
			frameH := readLE24(hdr[9:12]) + 1
			if err := validateImageConfig(image.Config{Width: frameW, Height: frameH}); err != nil {
				return nil, err
			}
			payload, err := io.ReadAll(io.LimitReader(chunkData, int64(chunkLen)-16))
			if err != nil {
				return nil, err
			}
			frameImg, err := decodeANMFFramePayload(payload, frameW, frameH)
			if err != nil {
				return nil, err
			}
			if frameX == 0 && frameY == 0 && frameW == canvasW && frameH == canvasH {
				return frameImg, nil
			}
			canvas := image.NewNRGBA(image.Rect(0, 0, canvasW, canvasH))
			dstRect := image.Rect(frameX, frameY, frameX+frameW, frameY+frameH).Intersect(canvas.Bounds())
			if !dstRect.Empty() {
				draw.Draw(canvas, dstRect, frameImg, frameImg.Bounds().Min, draw.Src)
			}
			return canvas, nil
		}
	}
}

func decodeANMFFramePayload(payload []byte, frameW, frameH int) (image.Image, error) {
	var alphPayload []byte
	var streamID riff.FourCC
	var streamPayload []byte

	pos := 0
	for pos+8 <= len(payload) {
		id := riff.FourCC{payload[pos], payload[pos+1], payload[pos+2], payload[pos+3]}
		sz := int(binary.LittleEndian.Uint32(payload[pos+4 : pos+8]))
		pos += 8
		if sz < 0 || pos+sz > len(payload) {
			return nil, errors.New("webp: truncated ANMF subchunk")
		}
		chunkBytes := payload[pos : pos+sz]
		pos += sz
		if sz%2 == 1 && pos < len(payload) {
			pos++
		}
		switch id {
		case fccALPH:
			if len(alphPayload) == 0 {
				alphPayload = chunkBytes
			}
		case fccVP8, fccVP8L:
			streamID = id
			streamPayload = chunkBytes
		}
		if len(streamPayload) > 0 {
			break
		}
	}
	if len(streamPayload) == 0 {
		return nil, errors.New("webp: ANMF frame missing image bitstream")
	}

	var body bytes.Buffer
	body.Write(fccWEBP[:])
	if len(alphPayload) > 0 {
		var vp8x [10]byte
		vp8x[0] = 1 << 4
		writeLE24(vp8x[4:7], frameW-1)
		writeLE24(vp8x[7:10], frameH-1)
		writeRIFFChunk(&body, fccVP8X, vp8x[:])
		writeRIFFChunk(&body, fccALPH, alphPayload)
	}
	writeRIFFChunk(&body, streamID, streamPayload)

	var single bytes.Buffer
	var riffHdr [8]byte
	copy(riffHdr[:4], []byte{'R', 'I', 'F', 'F'})
	binary.LittleEndian.PutUint32(riffHdr[4:8], uint32(body.Len()))
	single.Write(riffHdr[:])
	single.Write(body.Bytes())

	return webp.Decode(&single)
}

func writeRIFFChunk(dst *bytes.Buffer, id riff.FourCC, body []byte) {
	var hdr [8]byte
	copy(hdr[:4], id[:])
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(len(body)))
	dst.Write(hdr[:])
	dst.Write(body)
	if len(body)%2 == 1 {
		dst.WriteByte(0)
	}
}
