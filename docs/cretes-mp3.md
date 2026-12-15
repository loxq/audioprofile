# Crêtes après encodage mp3

[← Retour au README](../README.md)

Le [limiteur](briques.md#limiteur) borne les échantillons du PCM qu'il rend. L'encodage mp3 transforme ensuite le signal : une fois décodé, il peut dépasser ce plafond, et même la pleine échelle (0 dBFS). Un lecteur qui décode en 16 bits écrête alors ces échantillons.

**En bref :** avant un encodage mp3, le plafond de −1 dBFS des profils `radio-*` ne suffit pas en dessous de 320 kbit/s. Baisser le plafond réduit les dépassements, au prix d'un peu de sonie. Un limiteur *true peak* n'y changerait pas grand-chose.

## Ce qui a été mesuré

Huit morceaux (les trois de `testdata/` et cinq autres, non versionnés), de −19,1 à −7,7 LUFS avant traitement, passés dans les sept profils `radio-*` à intensité 1, soit **56 fichiers par case**. Chaque fichier est encodé avec libmp3lame 3.100 (ffmpeg 6.1.1, débit constant, réglages par défaut), puis décodé en flottant, où rien n'est écrêté. Tout est en 44,1 kHz stéréo.

Deux façons d'alimenter la chaîne :

- **A** : le morceau tel quel, atténué de 1 dB au décodage, sans `-level` ;
- **B** : le morceau amené à −11 LUFS par un gain fixe, avec `-level -11`.

### Avec le plafond actuel (−1 dBFS)

Chaque case donne la crête maximale après décodage, puis le nombre de fichiers qui dépassent 0 dBFS.

| Débit      | A                 | B                 |
|------------|-------------------|-------------------|
| 96 kbit/s  | +2,4 dBFS (27/56) | +1,4 dBFS (27/56) |
| 128 kbit/s | +2,6 dBFS (23/56) | +1,8 dBFS (16/56) |
| 192 kbit/s | +2,0 dBFS (10/56) | +1,1 dBFS (8/56)  |
| 320 kbit/s | +0,1 dBFS (3/56)  | +0,2 dBFS (1/56)  |

Avant encodage, la crête d'échantillon est à −1,00 dBFS. Peu d'échantillons dépassent : dans le fichier le plus touché, 0,0025 % à 96 kbit/s, 0,0018 % à 128 et 0,0005 % à 192. L'effet à l'écoute n'a pas été évalué.

**L'encodeur dépasse aussi sans traitement.** Les mêmes morceaux, encodés sans passer par la bibliothèque (crêtes d'au plus 0 dBFS avant encodage), montent à +1,9 dBFS à 128 kbit/s, +1,0 à 160, +1,6 à 192, +0,9 à 256 et +0,6 à 320.

### Avec un plafond plus bas

Entrée A.

| Débit      | −1 dBFS (actuel)  | −2 dBFS           | −3 dBFS          |
|------------|-------------------|-------------------|------------------|
| 128 kbit/s | +2,6 dBFS (23/56) | +1,4 dBFS (8/56)  | +0,7 dBFS (2/56) |
| 160 kbit/s | +1,8 dBFS (13/56) | +0,7 dBFS (4/56)  | +0,2 dBFS (1/56) |
| 192 kbit/s | +2,0 dBFS (10/56) | +0,3 dBFS (2/56)  | −0,8 dBFS (0/56) |
| 256 kbit/s | +0,9 dBFS (9/56)  | −0,3 dBFS (0/56)  | −1,1 dBFS (0/56) |
| 320 kbit/s | +0,1 dBFS (3/56)  | −0,8 dBFS (0/56)  | −1,7 dBFS (0/56) |

Baisser le plafond coûte de la sonie : en moyenne 0,35 LU à −2 dBFS et 0,8 LU à −3 dBFS.

### Un limiteur *true peak* ?

Il a été simulé, hors de la bibliothèque : la sortie du profil est suréchantillonnée quatre fois, limitée de nouveau à −1 dBFS, puis ramenée à 44,1 kHz. La crête vraie avant encodage (mesurée par ffmpeg, `ebur128=peak=true`) descend alors de +1,5 à −0,8 dBFS au plus, mais il reste des dépassements après encodage : 19 fichiers sur 56 à 128 kbit/s (au plus +1,8 dBFS), 7 à 192 (+1,8), aucun à 320. L'essentiel du dépassement vient de l'encodage, pas des crêtes entre échantillons.

## Baisser le plafond

À partir de ces mesures, des points de départ selon le débit :

| Débit de l'encodeur | Plafond |
|---------------------|---------|
| 320 kbit/s          | −1 dBFS |
| 192 à 256 kbit/s    | −2 dBFS |
| 128 à 160 kbit/s    | −3 dBFS |

Ils ne garantissent pas l'absence de dépassement : il en reste en dessous de 256 kbit/s et, à 320, sur 3 fichiers sur 56 (+0,1 dBFS au plus).

Le plafond de sortie se règle avec `live.Pipeline.Ceiling`, propre à chaque flux, ou avec [`-ceiling`](cli.md#plafonner-la-sortie--ceiling) dans la commande :

```go
pl := live.Pipeline{Profile: "radio-hits", Intensity: 1, Rate: 44100, Channels: 2, Ceiling: -3} // flux à 128 kbit/s
build, _ := pl.Build(nil)
sw := audioprofile.NewSwitcher(src, pl.Rate, pl.Channels, build)
io.Copy(out, sw)
```

Aucune crête d'échantillon de la chaîne ne dépasse ce plafond, effets compris, y compris quand le niveau de la source est donné (`Level`). Sur un profil à limiteur sans effets, cela revient à abaisser son limiteur, ce qui a été mesuré ici. Avec un autre profil, un ampli ou des effets, un limiteur est ajouté en fin de chaîne : le plafond est tenu, mais ces cas n'ont pas été mesurés après encodage.

Sans le paquet `live`, baissez le plafond du limiteur du profil (`ProfileSettings.Limiter.CeilingDB`, ou `limiter: {ceiling: -3}` dans le [fichier de réglages](reglage.md)).

## Les limites de la mesure

- Seuls les profils `radio-*` sont mesurés. Les autres profils n'ont pas de limiteur sans niveau de source ; leur en ajouter un change aussi leur gain automatique.
- Un seul encodeur, en débit constant. Un autre encodeur, un débit variable ou d'autres réglages peuvent donner d'autres chiffres.
- La sonie perdue, les plafonds à −2 et −3 dBFS et les débits de 160 et 256 kbit/s sont mesurés avec l'entrée A seulement.
- Huit morceaux de musique, pas de parole.
