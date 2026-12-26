package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Master WAV format.
const (
	MasterRate     = 48000
	MasterChannels = 1
)

// maxSeconds limits the length of a master file (one hour, about 345 MB).
// A longer upload is cut, so a tiny upload cannot fill the disk.
var maxSeconds = 3600

// inputFormats maps the extension of an original to its ffmpeg demuxer.
var inputFormats = map[string]string{
	".webm": "matroska,webm",
	".mp4":  "mov,mp4,m4a,3gp,3g2,mj2",
	".ogg":  "ogg",
}

// convertTimeout limits one ffmpeg run.
const convertTimeout = 2 * time.Minute

// ToMaster converts src (webm/opus or mp4/aac) to a 48 kHz mono 16-bit WAV at dst.
// ffmpeg runs without a shell. A failed run removes nothing: the caller cleans up.
//
// The upload is untrusted. The file extension picks the input demuxer, so a
// playlist or concat file cannot pass as audio, and only the file protocol is
// allowed, so ffmpeg cannot open other files or URLs named inside the input.
func ToMaster(ctx context.Context, ffmpegPath, src, dst string) error {
	format, ok := inputFormats[strings.ToLower(filepath.Ext(src))]
	if !ok {
		return fmt.Errorf("unsupported input extension %q", filepath.Ext(src))
	}
	ctx, cancel := context.WithTimeout(ctx, convertTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-nostdin", "-y", "-protocol_whitelist", "file", "-f", format, "-i", "file:"+src,
		"-vn", "-ac", strconv.Itoa(MasterChannels), "-ar", strconv.Itoa(MasterRate),
		"-t", strconv.Itoa(maxSeconds), "-c:a", "pcm_s16le", "-f", "wav", "file:"+dst)
	var out bytes.Buffer
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg: %w: %s", err, tail(out.String(), 400))
	}
	return nil
}

// ToPreview encodes the master WAV file to a FLAC file at dst. FLAC is
// lossless, and the command sets no sample rate and no channel count, so the
// preview has the same sample rate, channels and sample count as the master.
// ffmpeg runs without a shell and reads only the file protocol. A failed run
// removes nothing: the caller cleans up.
func ToPreview(ctx context.Context, ffmpegPath, master, dst string) error {
	ctx, cancel := context.WithTimeout(ctx, convertTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-nostdin", "-y", "-protocol_whitelist", "file", "-f", "wav", "-i", "file:"+master,
		"-vn", "-c:a", "flac", "-f", "flac", "file:"+dst)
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
		"-of", "json", "file:"+file)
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
