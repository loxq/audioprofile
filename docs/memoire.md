# Mémoire et charge

[← Retour au README](../README.md)

La chaîne de diffusion ne charge jamais un morceau en mémoire : elle travaille au fil de l'eau, avec des tampons dont la taille ne dépend pas de la durée. Seuls `NormalizeLoudness` et les options `-ab` et `-target-lufs` de la commande gardent un morceau entier en mémoire, et aucun n'a sa place dans une diffusion.

## Ce qui a été mesuré

La chaîne d'une webradio : profil `radio-hits` avec un niveau de source à −15 LUFS, un [`Switcher`](streaming.md#le-switcher) qui change de profil toutes les 3 minutes d'audio, et deux [`Meter`](mesure.md#mesure-en-continu-meter) (entrée et sortie). La source est un extrait de 10 s en boucle, en 44,1 kHz stéréo, lue plus vite que le temps réel. Go 1.27, linux/amd64, machine à 12 fils d'exécution.

### Un flux, 4 heures d'audio

| Audio traité | Tas Go vivant | Mémoire résidente (RSS) | Alloué au total |
|---|---|---|---|
| source seule, sans chaîne | 2,2 Mo | 7,6 Mo | 2 Mo |
| 1 min | 3,2 Mo | 16,1 Mo | 5 Mo |
| 30 min | 3,2 Mo | 15,4 Mo | 6 Mo |
| 60 min | 3,2 Mo | 15,7 Mo | 7 Mo |
| 180 min | 3,2 Mo | 18,0 Mo | 12 Mo |
| 240 min | | 17,6 Mo | 14 Mo |

Le tas vivant ne croît pas avec la durée. Le pic de mémoire résidente est de 18,4 Mo. La chaîne ajoute environ **1 Mo de tas vivant** et une dizaine de Mo de mémoire résidente.

### Dix flux simultanés, 20 minutes chacun

Tas vivant autour de 11,6 Mo (environ 1 Mo par flux), mémoire résidente de 31 à 35 Mo, pic à 35,4 Mo, 33 Mo alloués au total.

### Allocations et charge

- **En régime établi, la chaîne n'alloue rien** : ses tampons sont réutilisés, et un test le vérifie pour tous les profils (`alloc_test.go`). Ce qui s'ajoute au fil des heures vient pour l'essentiel de la construction d'une nouvelle chaîne à chaque changement de profil. Sur 4 heures d'un flux : 13 passages du ramasse-miettes.
- Avant la réutilisation des tampons, la même mesure allouait environ 32 Mo par minute d'audio et par flux (7,7 Go et 2 371 passages sur 4 heures).
- **Charge** : un flux seul traité à 30 fois le temps réel, soit 3 à 4 % d'un cœur ; dix flux à la fois, 186 fois le temps réel au total.

## Les limites de la mesure

- Les 4 heures sont des heures **d'audio**, traitées en 8 minutes : ce n'est pas un service qui tourne pendant des heures ou des jours.
- Ni le décodage mp3, ni l'encodage, ni l'envoi vers Icecast, ni le panneau web ne sont comptés.
- La charge dépend de la machine et du profil.
