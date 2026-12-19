# Memory and load

[← Back to the README](../README.md)

The broadcast chain never loads a track in memory: it works in a streaming fashion, with buffers whose size does not depend on the duration. Only `NormalizeLoudness` and the command's `-ab` and `-target-lufs` options keep a whole track in memory, and none of them belongs in a broadcast.

## What was measured

The chain of a web radio: `radio-hits` profile with a source level of −15 LUFS, a [`Switcher`](streaming.md#the-switcher) that changes profile every 3 minutes of audio, and two [`Meter`s](measurement.md#continuous-measurement-meter) (input and output). The source is a 10 s excerpt in a loop, in 44.1 kHz stereo, read faster than real time. Go 1.27, linux/amd64, machine with 12 threads.

### One stream, 4 hours of audio

| Audio processed | Live Go heap | Resident memory (RSS) | Total allocated |
|---|---|---|---|
| source alone, no chain | 2.2 MB | 7.6 MB | 2 MB |
| 1 min | 3.2 MB | 16.1 MB | 5 MB |
| 30 min | 3.2 MB | 15.4 MB | 6 MB |
| 60 min | 3.2 MB | 15.7 MB | 7 MB |
| 180 min | 3.2 MB | 18.0 MB | 12 MB |
| 240 min | | 17.6 MB | 14 MB |

The live heap does not grow with the duration. The resident memory peak is 18.4 MB. The chain adds about **1 MB of live heap** and about ten MB of resident memory.

### Ten simultaneous streams, 20 minutes each

Live heap around 11.6 MB (about 1 MB per stream), resident memory from 31 to 35 MB, peak at 35.4 MB, 33 MB allocated in total.

### Allocations and load

- **In steady state, the chain allocates nothing**: its buffers are reused, and a test checks it for all profiles (`alloc_test.go`). What adds up over the hours mostly comes from building a new chain at each profile change. Over 4 hours of one stream: 13 garbage collector runs.
- Before the buffers were reused, the same measurement allocated about 32 MB per minute of audio and per stream (7.7 GB and 2,371 runs over 4 hours).
- **Load**: a single stream processed at 30 times real time, i.e. 3 to 4% of one core; ten streams at once, 186 times real time in total.

## The limits of the measurement

- The 4 hours are hours **of audio**, processed in 8 minutes: this is not a service running for hours or days.
- Neither the mp3 decoding, nor the encoding, nor the sending to Icecast, nor the web panel are counted.
- The load depends on the machine and on the profile.
