// Command server starts the Voiceover Studio HTTP server.
package main

import (
	"log"
	"net/http"
	"os"
	"os/exec"
	"time"

	voiceoverstudio "voiceover-studio"
	"voiceover-studio/internal/api"
	"voiceover-studio/internal/config"
	"voiceover-studio/internal/edl"
	"voiceover-studio/internal/provider"
	"voiceover-studio/internal/store"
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
	st, err := store.New(cfg.DataDir)
	if err != nil {
		return err
	}
	// A missing ffmpeg does not stop the start: uploads return an error.
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		log.Printf("warning: ffmpeg not found on PATH; recording uploads are off")
		ffmpeg = ""
	}
	// Pause detection needs ffprobe too. Without it, the Find pauses button returns an error.
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		log.Printf("warning: ffprobe not found on PATH; pause detection is off")
		ffprobe = ""
	}
	srv, err := api.New(web.FS, cfg.ASR.Provider, cfg.LLM.Provider, st, ffmpeg, ffprobe, edl.Settings{
		MinPauseMS:  cfg.Pauses.MinPauseMS,
		KeepPauseMS: cfg.Pauses.KeepPauseMS,
		ThresholdDB: cfg.Pauses.ThresholdDB,
	})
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
