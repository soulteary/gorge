package main

import (
	"fmt"
	"os"
	"time"

	"github.com/soulteary/gorge/go/internal/imagetransform"
	"github.com/soulteary/gorge/go/internal/platform/config"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func main() {
	if err := run(imagetransform.New, (*httpx.Server).Run); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(open func(string, string, int, time.Duration) (*imagetransform.Service, error), serve func(*httpx.Server) error) error {
	cfg := config.LoadBase(":8190")
	if cfg.ServiceToken == "" {
		return fmt.Errorf("gorge-image requires GORGE_SERVICE_TOKEN")
	}
	s, err := open(config.EnvStr("convert", "GORGE_IMAGE_BINARY"), config.EnvStr("/etc/gorge/image", "GORGE_IMAGE_POLICY_DIR"), config.EnvInt(2, "GORGE_IMAGE_CONCURRENCY"), time.Duration(config.EnvInt(10, "GORGE_IMAGE_TIMEOUT_SEC"))*time.Second)
	if err != nil {
		return fmt.Errorf("gorge-image initialization failed: %w", err)
	}
	if fontPath := config.EnvStr("", "GORGE_IMAGE_MEME_FONT"); fontPath != "" {
		raw, err := os.ReadFile(fontPath)
		if err == nil {
			err = s.SetMemeFont(raw)
		}
		if err != nil {
			return fmt.Errorf("invalid meme font: %w", err)
		}
	}
	// 4 KiB UTF-8 captions expand to about 5.5 KiB in base64 headers, beyond
	// Fiber's default 4 KiB request header buffer.
	server := httpx.New(httpx.Config{ListenAddr: cfg.ListenAddr, BodyLimit: "16M", ReadBufferSize: 8 << 10, Ready: s.Ready})
	imagetransform.RegisterRoutes(server.App(), s, cfg.ServiceToken)
	return serve(server)
}
