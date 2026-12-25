// Package edl holds the edit decision list (EDL) of a recording.
//
// An EDL names the parts of the source recording that an edit removes or
// shortens. The source file never changes. The package also converts time
// between the source and the edited result (see TimeMap). Pause detection
// (issue #11) writes the EDL. Package align finds the filler, false-start and
// retake segments, and Merge adds them to the EDL. Rendering (issue #12) and the editor (issue #13)
// read it.
package edl
