//go:build goolm && sqlite_fts5

package main

import (
	"context"
	"fmt"
	"image"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gammons/slk/internal/config"
	"github.com/gammons/slk/internal/debuglog"
	emojiwidth "github.com/gammons/slk/internal/emoji"
	imgpkg "github.com/gammons/slk/internal/image"
	"github.com/gammons/slk/internal/matrix"
	"github.com/gammons/slk/internal/ui"
	"github.com/gammons/slk/internal/ui/imgrender"
	"github.com/gammons/slk/internal/ui/messages"
)

// matrixImageCacheDir holds downloaded images, decrypted ones included,
// so it is the Matrix engine's own and is removed on logout.
func matrixImageCacheDir() string {
	return filepath.Join(matrixCacheDir(), "images")
}

// matrixImages is the image pipeline the Matrix startup wires: the
// terminal output every frame goes through, the image context (built
// again with the program's Send once it exists), and the fetcher and
// protocol the avatars share. fetcher is nil when images are off.
type matrixImages struct {
	output       *imgpkg.FrameOutput
	context      func(send func(tea.Msg)) imgrender.ImageContext
	emojiContext func(send func(tea.Msg)) messages.EmojiContext
	fetcher      *imgpkg.Fetcher
	proto        imgpkg.Protocol
}

// setupMatrixImages settles the terminal's image protocol
// (detectTerminalImages, as for Slack) and wires inline images into app,
// fetching Matrix media through b, which downloads and decrypts it. It
// probes the terminal, so it must run before bubbletea takes stdin. On
// any failure images stay off and the TUI shows link lines.
func setupMatrixImages(cfg config.Config, app *ui.App, b *matrix.Backend) matrixImages {
	sixelFrames := imgpkg.NewSixelFrameStore()
	output := imgpkg.NewFrameOutput(os.Stdout, sixelFrames)
	imgpkg.KittyOutput = output.SideChannel()
	app.SetSixelFrameStore(sixelFrames)
	off := matrixImages{output: output, context: func(func(tea.Msg)) imgrender.ImageContext {
		return imgrender.ImageContext{Protocol: imgpkg.ProtoOff}
	}, emojiContext: func(func(tea.Msg)) messages.EmojiContext { return messages.EmojiContext{} }}

	proto, pxW, pxH := detectTerminalImages(cfg)
	// Standard emoji images work from the CDN in Matrix too; only
	// custom workspace emoji are Slack-specific.
	emojiImageMode := cfg.Appearance.EmojiImages == "on" && proto == imgpkg.ProtoKitty
	emojiwidth.SetImageMode(emojiImageMode, cfg.Appearance.EmojiCells)
	emojiwidth.SetSixelInlineMode(proto == imgpkg.ProtoSixel && cfg.Appearance.EmojiImages == "on", cfg.Appearance.EmojiCells)
	app.SetImageProtocol(proto)
	if proto == imgpkg.ProtoOff {
		return off
	}
	cache, err := imgpkg.NewCache(matrixImageCacheDir(), cfg.Cache.MaxImageCacheMB)
	if err != nil {
		debuglog.ImgRender("image cache: %v; images off", err)
		app.SetImageProtocol(imgpkg.ProtoOff)
		return off
	}
	fetcher := imgpkg.NewFetcher(cache, nil)
	fetcher.SetDownloader(func(ctx context.Context, ref string) ([]byte, string, error) {
		if strings.HasPrefix(ref, "mxc://") || strings.HasPrefix(ref, "matrix-event:") {
			return b.FetchImage(ctx, ref)
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ref, nil)
		if err != nil {
			return nil, "", err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, "", fmt.Errorf("http %d", resp.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			return nil, "", err
		}
		return data, resp.Header.Get("Content-Type"), nil
	})
	// [general] image_loading, as for Slack. Matrix media comes through
	// the user's own homeserver, so it loads like a trusted host's.
	imageMode, _ := imgpkg.ParseLoadMode(cfg.General.ImageLoading)
	policy := imgpkg.NewLoadPolicy(imageMode, cfg.General.TrustedImageHosts)
	policy.TrustScheme(matrix.MediaScheme, "your homeserver")
	fetcher.SetLoadPolicy(policy)
	fetcher.ConfigurePrerender(proto)
	if proto == imgpkg.ProtoKitty {
		fetcher.ConfigurePrerenderKitty(imgpkg.KittyRendererInstance())
	}
	app.SetImageFetcher(fetcher)

	ctx := func(send func(tea.Msg)) imgrender.ImageContext {
		return imgrender.ImageContext{
			Protocol:    proto,
			Fetcher:     fetcher,
			KittyRender: imgpkg.KittyRendererInstance(),
			CellPixels:  image.Pt(pxW, pxH),
			MaxRows:     cfg.Appearance.MaxImageRows,
			MaxCols:     cfg.Appearance.MaxImageCols,
			Policy:      policy,
			SendMsg:     send,
		}
	}
	emojiCtx := func(send func(tea.Msg)) messages.EmojiContext {
		return messages.EmojiContext{
			PlaceCtx: emojiwidth.PlaceContext{
				Fetcher: fetcher,
				SendMsg: func(v any) {
					if send != nil {
						if msg, ok := v.(tea.Msg); ok {
							send(msg)
						}
					}
				},
			},
			Cells: cfg.Appearance.EmojiCells,
		}
	}
	app.SetImageContext(ctx(nil))
	app.SetEmojiContext(emojiCtx(nil))
	return matrixImages{output: output, context: ctx, emojiContext: emojiCtx, fetcher: fetcher, proto: proto}
}
