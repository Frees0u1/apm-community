// Package pipeline holds the audio processing steps.
//
// It converts an upload to the master WAV file (ToMaster), reads file
// properties (Probe) and finds long pauses in the master file (Detect).
package pipeline
