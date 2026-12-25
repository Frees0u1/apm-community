package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"time"
)

// Master WAV format.
const (
	MasterRate     = 48000
	MasterChannels = 1
)

// convertTimeout limits one ffmpeg run.
const convertTimeout = 2 * time.Minute

// ToMaster converts src (webm/opus or mp4/aac) to a 48 kHz mono 16-bit WAV at dst.
// ffmpeg runs without a shell. A failed run removes nothing: the caller cleans up.
func ToMaster(ctx context.Context, ffmpegPath, src, dst string) error {
	ctx, cancel := context.WithTimeout(ctx, convertTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-nostdin", "-y", "-i", src,
		"-vn", "-ac", strconv.Itoa(MasterChannels), "-ar", strconv.Itoa(MasterRate),
		"-c:a", "pcm_s16le", dst)
	var out bytes.Buffer
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg: %w: %s", err, tail(out.String(), 400))
	}
	return nil
}

// Info describes an audio file.
type Info struct {
	SampleRate int
	Channels   int
	Duration   time.Duration
}

// Probe reads the sample rate, channel count and duration with ffprobe.
func Probe(ctx context.Context, ffprobePath, file string) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffprobePath,
		"-v", "error", "-select_streams", "a:0",
		"-show_entries", "stream=sample_rate,channels:format=duration",
		"-of", "json", file)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return Info{}, fmt.Errorf("ffprobe: %w: %s", err, tail(errb.String(), 400))
	}
	var r struct {
		Streams []struct {
			SampleRate string `json:"sample_rate"`
			Channels   int    `json:"channels"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		return Info{}, fmt.Errorf("ffprobe output: %w", err)
	}
	if len(r.Streams) == 0 {
		return Info{}, fmt.Errorf("ffprobe: no audio stream")
	}
	rate, err := strconv.Atoi(r.Streams[0].SampleRate)
	if err != nil {
		return Info{}, fmt.Errorf("ffprobe sample rate: %w", err)
	}
	secs, err := strconv.ParseFloat(r.Format.Duration, 64)
	if err != nil {
		return Info{}, fmt.Errorf("ffprobe duration: %w", err)
	}
	return Info{SampleRate: rate, Channels: r.Streams[0].Channels, Duration: time.Duration(secs * float64(time.Second))}, nil
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}
