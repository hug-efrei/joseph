# Joseph 📚

Une interface web ultra-légère et moderne pour naviguer dans une bibliothèque **BookOrbit**, optimisée spécifiquement pour les liseuses **Kobo**.

Joseph est une alternative moderne à COPS, écrite en **Go** pour la performance et la simplicité. Il ne lit plus aucune base Calibre ni aucun fichier sur disque : tout passe par l'API **OPDS** native de BookOrbit (catalogue, couvertures, téléchargements), en HTTP Basic Auth avec un utilisateur OPDS dédié.

## ✨ Fonctionnalités

  * **Kobo-First :** Interface noire et blanche, gros boutons tactiles, pas de JavaScript complexe.
  * **Ultra-rapide :** Backend en Go, bibliothèque standard `net/http` + `html/template` (pas de framework), rendu côté serveur, binaire statique.
  * **Natif BookOrbit :** Catalogue, recherche, couvertures et téléchargements consommés via l'OPDS de BookOrbit — aucune dépendance à Calibre.
  * **Recherche et filtres :** recherche par titre ou auteur ; bouton `≡` pour choisir une série ou un auteur dans une liste. Une série s'affiche dans l'ordre des tomes (Joseph trie lui-même : l'ordre de BookOrbit dépend d'un réglage du compte OPDS).
  * **Téléchargement :** un seul bouton « Télécharger », le format dépend de l'appareil (User-Agent) : sur **Kobo** un KEPUB (fichier kepub natif s'il existe, sinon l'EPUB converti à la volée en mémoire avec la bibliothèque Go de [kepubify](https://github.com/pgaskin/kepubify)), partout ailleurs (iPhone, ordinateur) un EPUB. Le nom de fichier ASCII est aussi dans l'URL (`/download/12/Titre.kepub.epub`) car le navigateur Kobo se fie à l'extension de l'URL. Un livre tout juste importé peut répondre « en cours de préparation » pendant une minute (409 de BookOrbit).

## Limite connue

L'OPDS de BookOrbit n'expose pas de route "un livre par id", seulement des flux de catalogue paginés/filtrés (qui contiennent déjà tout le détail par entrée). Joseph mémorise donc en RAM chaque livre vu lors du dernier parcours de liste ; la page de détail et le téléchargement s'appuient sur ce cache. En usage normal (parcourir → cliquer un livre) c'est invisible. Un lien direct vers `/book/:id` sans être passé par la liste au préalable (ex: favori navigateur ancien) peut afficher "Livre introuvable" si l'entrée n'est plus en cache — il suffit de revenir à la liste.

## Prérequis côté BookOrbit

1. L'OPDS doit être activé (Réglages > OPDS, activé par défaut).
2. Créer un utilisateur OPDS dédié à Joseph (Réglages > OPDS > Ajouter un utilisateur), distinct du compte web principal — Joseph n'a jamais besoin du mot de passe du compte principal.

## 🚀 Installation dans un LXC (scénario recommandé)

Joseph est prévu pour tourner nativement dans son propre LXC (Proxmox), à côté du LXC BookOrbit — pas de Docker requis, un simple binaire Go + un service systemd, comme le reste des services `dns_xxx`/`port_xxx` de ce style de homelab.

1. Créer un LXC Debian ou Ubuntu (template standard, quelques centaines de Mo suffisent ; la conversion kepub d'un livre se fait en mémoire, environ 2 à 3 fois la taille de l'EPUB).
2. Dans le LXC, en root :

   ```bash
   curl -fsSL https://raw.githubusercontent.com/hug-efrei/joseph/main/install.sh | bash
   ```

   À la première installation, sans variables d'environnement, le script demande `BOOKORBIT_URL`, l'utilisateur et le mot de passe OPDS.

   Pour une installation non interactive :

   ```bash
   BOOKORBIT_URL=http://192.168.1.24:3000 \
   BOOKORBIT_OPDS_USER=joseph \
   BOOKORBIT_OPDS_PASSWORD=xxxxx \
   bash install.sh
   ```

Le script installe ou met à jour Go (dernière version stable de go.dev, SHA256 vérifié), crée un utilisateur système `joseph` dédié (pas root), compile le binaire, écrit `/opt/joseph/.env` (permissions 600) et un service systemd `joseph.service` (`Restart=on-failure`), puis le démarre. Relancer le script met à jour une installation existante (git pull + rebuild + restart, `JOSEPH_REF` pour une autre branche que `main`) : il reprend la config de `/opt/joseph/.env` sans rien redemander et vide le cache des couvertures.

```bash
pct exec <id> -- bash /opt/joseph/install.sh
```

Gestion du service :

```bash
systemctl status joseph
journalctl -u joseph -f
```

Pour l'exposer automatiquement via Caddy (convention hve), ajouter les tags `dns_joseph;port_8080` sur le LXC dans Proxmox.
