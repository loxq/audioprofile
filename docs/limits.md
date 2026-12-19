# Known limits

[← Back to the README](../README.md)


- The output-level regulation (`ApplyProfileToTarget`) is only in the library: `live.Pipeline`, the command and the panel do not expose it yet.
- Across a profile change, the regulation carries over the correction it had reached (`LevelTarget.State`), not a loudness: a new profile whose own offset is less accurate than the previous one's starts with that gap added, and the loop then takes some seconds to take it out. This has not been measured on a change of profile, only on a change of settings and of target.
- The regulation holds the mean of the short-term loudness (3 s windows, in dB), not the integrated loudness of a track: on the two tracks measured, the integrated loudness of the output reads 0.15 to 0.64 LU above the target (see [Steering the output level](profiles.md#steering-the-output-level)). Material that is mostly under −50 LUFS (fewer than 1 s of signal in the 3 s window) is not regulated: the gain stays where it is. The correction is limited to ±6 dB around its starting value by default, and it has not been judged by ear (pumping, speed of the correction).
- Keeping the level (`ApplyProfileAtLevel`) relies on an average gap per profile, measured on five tracks: it is neither an R128 normalization nor a per-track guarantee.
- No handling of WAV headers or of formats other than s16le.
- The `BassBoost`, `MidBoost` and `TrebleBoost` presets have their frequencies and maximum gain fixed in the code (constants `cutoffHz`, `midCenterHz`, `midQ`, `trebleCutoffHz` and `maxGainDB`); use `Equalizer` to tune them.
- `-ab`, `-target-lufs` and `NormalizeLoudness` work in memory: about 60 MB per minute of stereo at 44.1 kHz (measured: 232 to 247 MB for a track of nearly 4 minutes). Only the profiles, `-loudness` and `MeasureLoudness` stay streaming.
- The loudness measurement weights all channels the same way (exact in mono and stereo, approximate for 5.1), and the peak ceiling applies to sample values, not to inter-sample peaks (*true peak*).
- The parameters of the profiles (including `radio-*`) have not been recalibrated on loudness: their settings remain those of a calibration on the level of a sine and on the RMS level. The "before / after" loudness is measured with `-loudness`, and `-target-lufs` or `-ab` allow comparing at equal loudness.
- The `radio-*` profiles have not been validated by ear either. Their settings are starting points, set by measurement on three tracks: level, peak, dynamic range and mid/side.
- The de-esser has an absolute threshold and has not been tried on voice; on music, it also attenuates cymbals. The exciter is only clear on fairly strong treble.
- The reverb tail is cut at the end of the stream (same length as the input); the algorithm (Freeverb) is known for its slightly metallic coloration on very sustained sounds, and the filter lengths are fixed (no fine control of the character of the room).
- The transient shaper has no look-ahead (the very first milliseconds of a sound are not reached) and its soft ceiling limits the effect on masters whose peaks are already at 0 dBFS.
- The split filters of the multiband compressor are minimum-phase, not linear-phase. The limiter bounds sample peaks (not inter-sample peaks) and adds no saturation or soft clipping on top. After an mp3 encoding, the output may exceed 0 dBFS with the −1 dBFS ceiling of the `radio-*` profiles ([measurements and tuning](mp3-peaks.md)).
- Above intensity 1, the volume drops and the level is no longer calibrated on the input; a full-scale signal (0 dBFS) can clip more widely than at intensity 1 (Pop, Vocal).
- The settings of the profiles have not been validated by ear: they are checked by measurement (shape of the curves, levels) but remain starting points to refine.
- The compressor has no look-ahead: a very brief peak goes through during the attack time. Only the [`Limiter`](blocks.md#limiter) guarantees a ceiling. A signal at full scale (0 dBFS) from its first sample can therefore clip briefly with a profile without a limiter (Pop, Vocal); at −3 dBFS, no profile clips. Outside the profiles, a strong equalization gain on a signal already close to saturation is clipped (distortion).
- The profiles and presets with saturation are calibrated at −18 dBFS: on a very loud master, the saturation compresses the strong passages and the volume drops (down to −6 dB measured on a track with RMS −9.7 dBFS).
- The oversampling of the saturation strongly reduces aliasing but does not eliminate it (−25 dB measured on an extreme case), and its filters slightly round off the extreme treble of the saturated profiles.
- The saturation dosage depends on frequency: the automatic gain compensates the drive where the equalization is below its peak, so the grain is mostly heard in the bass.
