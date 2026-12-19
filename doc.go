// Package audioprofile is a library of composable audio processing blocks for Go, with a few carefully tuned
// presets. Each block takes a PCM stream and returns another one, on the fly, without loading the file into
// memory.
//
// # The principle
//
// All blocks have the same shape: they take a PCM [io.Reader], the sample rate and the number of channels, and
// return an [io.Reader]. They chain together like filters:
//
//	r := audioprofile.HighPassFilter(src, 44100, 2, 80, 2)
//	r = audioprofile.Compressor(r, 44100, 2, audioprofile.CompressorSettings{ThresholdDB: -18, Ratio: 3, AttackMs: 10, ReleaseMs: 120})
//	r = audioprofile.Limiter(r, 44100, 2, audioprofile.LimiterSettings{CeilingDB: -1})
//
// Nothing is computed until r is read. Filter state is kept per channel: mono, stereo and multichannel all work.
// When a setting has no effect (zero intensity, zero mix, zero sample rate), the stream is returned as is, and the
// output length equals the input length.
//
// # The format
//
// 16-bit signed PCM, little-endian, interleaved (s16le), with no header: no WAV, no other container. An incomplete
// frame at the end of the stream is ignored.
//
// # Profiles
//
// [ApplyProfile] applies a predefined profile (Rock, Pop, Jazz, Tube, the radio profiles…) with an adjustable intensity.
// [Profile.Settings] gives its full settings, which you can modify before applying them with [ApplyProfileSettings].
// [ApplyProfileAtLevel] applies a profile to a source of known loudness (normalized files) and returns the stream at
// that level. [ApplyProfileToTarget] does the same with a loudness regulated in a closed loop on a target in LUFS.
// [TubeAmp] and its presets ([AmpClean], [AmpCrunch], [AmpLead]) simulate a tube amplifier.
//
// # The blocks
//
//   - equalization: [Equalizer], [HighPassFilter], [LowPassFilter], [NotchFilter], [BassBoost], [MidBoost], [TrebleBoost]
//   - dynamics: [Compressor], [ParallelCompressor], [MultibandCompressor], [Limiter], [Gate], [DeEsser], [TransientShaper]
//   - color: [TubeAmp], [Exciter], [LoFi]
//   - modulation, echo, reverb: [Chorus], [Flanger], [Delay], [Reverb]
//   - stereo image: [StereoWidth], [Crossfeed]
//
// # Measuring and comparing
//
// [MeasureLoudness] and [LoudnessMeter] measure loudness (EBU R128). [NormalizeLoudness] brings a track to a target
// loudness under a peak ceiling. [MatchGains], [ApplyGain] and [Alternate] compare the original and the processed
// signal at equal loudness, so that the louder one does not win.
//
// [Meter] measures a stream continuously, without modifying it: peak and RMS level per channel, momentary and
// short-term loudness, spectrum in 64 bands. A Meter before the chain and one after it show what the chain does: this
// is the basis of a VU meter, an analyzer, or radio monitoring. [BandsResponse] and [ProfileSettings.EQResponse] give
// the equalizer curve, to be drawn over this spectrum.
//
// # Tuning live
//
// [Switcher] is a stream whose chain can be replaced during playback, without clicks: the new chain is warmed up on
// the history, then a crossfade goes from the old chain to the new one. It is the basis of tuning by ear. Around it,
// separate packages provide the tooling, to be kept for development:
//
//   - github.com/loxq/audioprofile/fx: effects by name, "delay:time=300" becomes a built and validated effect;
//   - github.com/loxq/audioprofile/config: the YAML settings file;
//   - github.com/loxq/audioprofile/live: the requested chain, hot reloading of the file, the wired-up panel;
//   - github.com/loxq/audioprofile/panel: the web panel of sliders.
//
// This package has no external dependency. The detailed documentation of each block is in the docs/ folder of the
// repository, and the examples on this page are tests: they run with the rest.
package audioprofile
