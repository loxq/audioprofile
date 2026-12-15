# Morceaux d'essai

Les fichiers audio de ce dossier sont sous licence [Creative Commons Zero (CC0 1.0)](https://creativecommons.org/publicdomain/zero/1.0/deed.fr) : on peut les copier, les modifier et les redistribuer, y compris à des fins commerciales, sans demander d'autorisation ni citer d'auteur. La licence [MIT](../LICENSE) du dépôt ne s'applique pas à eux.

| Fichier        | Durée  | Format               |
|----------------|--------|----------------------|
| `sample01.mp3` | 11 s   | mp3, 24 kHz, stéréo  |
| `sample02.mp3` | 62 s   | mp3, 24 kHz, stéréo  |
| `sample03.mp3` | 231 s  | mp3, 44,1 kHz, stéréo |

Ils servent aux essais et aux mesures citées dans la documentation. La bibliothèque lit du PCM s16le : convertissez-les d'abord, par exemple avec `ffmpeg -i testdata/sample01.mp3 -f s16le -ar 44100 -ac 2 sample01.raw`.
