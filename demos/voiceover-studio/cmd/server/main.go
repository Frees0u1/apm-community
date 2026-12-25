// Command server starts the Voiceover Studio HTTP server.
package main

import (
	"log"
	"net/http"
	"os"
	"time"

	voiceoverstudio "voiceover-studio"
	"voiceover-studio/internal/api"
	"voiceover-studio/internal/config"
	"voiceover-studio/internal/provider"
	"voiceover-studio/web"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg, err := config.Load(voiceoverstudio.Defaults, "config.local.toml", os.Getenv)
	if err != nil {
		return err
	}
	// The providers are built now so that a bad name stops the start.
	// Later children pass them to the handlers.
	if _, err := provider.NewASR(cfg.ASR.Provider); err != nil {
		return err
	}
	if _, err := provider.NewLLM(cfg.LLM.Provider); err != nil {
		return err
	}
	srv, err := api.New(web.FS, cfg.ASR.Provider, cfg.LLM.Provider)
	if err != nil {
		return err
	}
	log.Printf("listening on http://%s", cfg.Addr)
	hs := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	return hs.ListenAndServe()
}
