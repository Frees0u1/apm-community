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
	// The LLM provider makes no network call until the first request.
	if _, err := provider.NewASR(cfg.ASR.Provider); err != nil {
		return err
	}
	llm, err := provider.NewLLM(provider.LLMOptions{
		Name:    cfg.LLM.Provider,
		BaseURL: cfg.LLM.BaseURL,
		Model:   cfg.LLM.Model,
		Timeout: cfg.LLM.TimeoutDuration(),
		Models:  cfg.LLM.Models,
	})
	if err != nil {
		return err
	}
	srv, err := api.New(web.FS, cfg.ASR.Provider, cfg.LLM.Provider, llm)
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
