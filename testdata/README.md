# Test tracks

The audio files in this folder are licensed under [Creative Commons Zero (CC0 1.0)](https://creativecommons.org/publicdomain/zero/1.0/deed.en): they can be copied, modified and redistributed, including for commercial purposes, without asking permission or crediting an author. The repository's [MIT](../LICENSE) license does not apply to them.

| File           | Length | Format               |
|----------------|--------|----------------------|
| `sample01.mp3` | 11 s   | mp3, 24 kHz, stereo  |
| `sample02.mp3` | 62 s   | mp3, 24 kHz, stereo  |
| `sample03.mp3` | 231 s  | mp3, 44.1 kHz, stereo |

They are used for the tests and for the measurements quoted in the documentation. The library reads s16le PCM: convert them first, for example with `ffmpeg -i testdata/sample01.mp3 -f s16le -ar 44100 -ac 2 sample01.raw`.
