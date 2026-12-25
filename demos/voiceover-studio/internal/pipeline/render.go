package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"voiceover-studio/internal/edl"
)

// RenderSettings are the settings of one render.
type RenderSettings struct {
	// CrossfadeMS is the crossfade at each cut, in milliseconds.
	CrossfadeMS int `json:"crossfade_ms"`
	// TargetLUFS is the loudness target of the result.
	TargetLUFS float64 `json:"target_lufs"`
}

// ErrNoMP3Encoder means this ffmpeg build has no libmp3lame.
var ErrNoMP3Encoder = errors.New("this ffmpeg has no libmp3lame encoder, so it cannot make MP3 files")

// truePeak and loudnessRange are the fixed loudnorm settings.
const (
	truePeak      = -1.5
	loudnessRange = 11
)

func sec(v float64) string { return strconv.FormatFloat(v, 'f', 6, 64) }

// FilterGraph builds the ffmpeg filter graph that keeps the given source
// intervals, joins them with a crossfade and normalizes the loudness. The
// input is stream [0:a] and the output is stream [out].
//
// A join uses acrossfade. acrossfade needs both sides to be longer than the
// crossfade, so a join where the piece before or after is shorter than twice
// the crossfade uses a plain concat instead.
// It returns the graph and the number of joins that use a crossfade.
func FilterGraph(kept []edl.Interval, s RenderSettings) (graph string, crossfades int, err error) {
	if len(kept) == 0 {
		return "", 0, errors.New("nothing is left after the cuts")
	}
	d := float64(s.CrossfadeMS) / 1000
	if !(d > 0) {
		return "", 0, fmt.Errorf("crossfade must be above 0, got %d ms", s.CrossfadeMS)
	}
	var b strings.Builder
	for i, k := range kept {
		if !(k.End > k.Start) || k.Start < 0 {
			return "", 0, fmt.Errorf("kept interval %d is invalid: %v", i, k)
		}
		fmt.Fprintf(&b, "[0:a]atrim=start=%s:end=%s,asetpts=PTS-STARTPTS[p%d];\n", sec(k.Start), sec(k.End), i)
	}
	cur := "p0"
	acc := kept[0].End - kept[0].Start // length of the joined stream so far
	for i := 1; i < len(kept); i++ {
		n := kept[i].End - kept[i].Start
		next := fmt.Sprintf("j%d", i)
		if acc >= 2*d && n >= 2*d {
			fmt.Fprintf(&b, "[%s][p%d]acrossfade=d=%s:c1=tri:c2=tri[%s];\n", cur, i, sec(d), next)
			acc += n - d
			crossfades++
		} else {
			fmt.Fprintf(&b, "[%s][p%d]concat=n=2:v=0:a=1[%s];\n", cur, i, next)
			acc += n
		}
		cur = next
	}
	fmt.Fprintf(&b, "[%s]loudnorm=I=%s:TP=%g:LRA=%d[out]\n", cur, strconv.FormatFloat(s.TargetLUFS, 'f', -1, 64), truePeak, loudnessRange)
	return b.String(), crossfades, nil
}

// RenderedSeconds returns the length of the rendered audio in seconds: the sum
// of the kept intervals minus one crossfade for each join that uses a crossfade.
func RenderedSeconds(kept []edl.Interval, s RenderSettings) float64 {
	_, crossfades, err := FilterGraph(kept, s)
	if err != nil {
		return 0
	}
	total := 0.0
	for _, k := range kept {
		total += k.End - k.Start
	}
	return total - float64(crossfades)*float64(s.CrossfadeMS)/1000
}

// Render cuts the kept intervals out of the master file and writes the result
// as a 48 kHz mono 16-bit WAV file at outWAV. It does not change the master file.
//
// The graph goes through a script file next to outWAV, so a long EDL cannot
// pass the limit on the length of an argument. The call uses the same input
// hardening as ToMaster: no stdin, no shell, only the file protocol, a fixed
// input demuxer and a file: prefix. The caller sets the time limit with ctx.
func Render(ctx context.Context, ffmpegPath, master, outWAV string, kept []edl.Interval, s RenderSettings) error {
	graph, _, err := FilterGraph(kept, s)
	if err != nil {
		return err
	}
	script, err := os.CreateTemp(filepath.Dir(outWAV), "filter-*.txt")
	if err != nil {
		return err
	}
	defer os.Remove(script.Name())
	if _, err := script.WriteString(graph); err != nil {
		script.Close()
		return err
	}
	if err := script.Close(); err != nil {
		return err
	}
	// ffmpeg 7 renamed -filter_complex_script to -/filter_complex and ffmpeg 8
	// may drop the old name: try the old name first, then the new one.
	err = runRender(ctx, ffmpegPath, master, outWAV, "-filter_complex_script", script.Name())
	var u *unknownOptionError
	if errors.As(err, &u) {
		err = runRender(ctx, ffmpegPath, master, outWAV, "-/filter_complex", script.Name())
	}
	return err
}

type unknownOptionError struct{ msg string }

func (e *unknownOptionError) Error() string { return e.msg }

func runRender(ctx context.Context, ffmpegPath, master, outWAV, flag, script string) error {
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-nostdin", "-hide_banner", "-y", "-protocol_whitelist", "file",
		"-f", "wav", "-i", "file:"+master,
		flag, script, "-map", "[out]",
		"-ar", strconv.Itoa(MasterRate), "-ac", strconv.Itoa(MasterChannels),
		"-c:a", "pcm_s16le", "-f", "wav", "file:"+outWAV)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := fmt.Sprintf("ffmpeg: %v: %s", err, tail(errb.String(), 400))
		if strings.Contains(errb.String(), "Unrecognized option") {
			return &unknownOptionError{msg}
		}
		return errors.New(msg)
	}
	return nil
}

// mp3Bitrate is the bit rate of the MP3 file.
const mp3Bitrate = "192k"

// EncodeMP3 encodes a WAV file as an MP3 file with libmp3lame.
// It returns ErrNoMP3Encoder when this ffmpeg build has no libmp3lame.
func EncodeMP3(ctx context.Context, ffmpegPath, wav, mp3 string) error {
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-nostdin", "-hide_banner", "-y", "-protocol_whitelist", "file",
		"-f", "wav", "-i", "file:"+wav,
		"-vn", "-map_metadata", "-1", "-c:a", "libmp3lame", "-b:a", mp3Bitrate,
		"-f", "mp3", "file:"+mp3)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		// The word libmp3lame is also in the normal stream map line, so match
		// only the messages that ffmpeg prints when the encoder is missing.
		msg := errb.String()
		if strings.Contains(msg, "Unknown encoder 'libmp3lame'") || strings.Contains(msg, "Encoder (codec mp3) not found") {
			return ErrNoMP3Encoder
		}
		return fmt.Errorf("ffmpeg: %w: %s", err, tail(errb.String(), 400))
	}
	return nil
}
