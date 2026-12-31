# Jarvis sur iPhone

Jarvis s'installe sur l'écran d'accueil de l'iPhone comme une application
web (PWA) : même code, mêmes pages, ouvertes en plein écran sans barre
Safari. Il n'y a pas d'application native (pas de Swift, pas d'App Store).

## Principe

- `jarvisapp` écoute toujours sur `127.0.0.1` seulement. Il n'ouvre aucun
  port de plus.
- **Tailscale Serve**, qui tourne sur la même machine, termine le TLS avec
  un certificat valide (`https://<machine>.<tailnet>.ts.net`) et relaie
  vers `http://127.0.0.1:8090`. Seuls les appareils de ton tailnet
  l'atteignent, par un tunnel chiffré (WireGuard).
- `--public-url` dit à Jarvis par quelle adresse il est aussi atteint, pour
  trois choses : accepter cette origine dans le contrôle d'origine, poser
  des cookies `Secure`, et utiliser la bonne adresse de retour pour la
  connexion Google.
- **L'authentification est obligatoire** : sans `~/.jarvis/oauth.json`,
  `--public-url` est refusé au démarrage (sinon tout appareil du tailnet
  entrerait sans connexion).

## Mise en place

1. Installer Tailscale sur la machine de Jarvis et sur l'iPhone, avec le
   même compte. Activer HTTPS dans la console Tailscale (DNS › HTTPS
   Certificates).
2. Sur la machine :

   ```
   tailscale serve --bg --https=443 http://127.0.0.1:8090
   tailscale serve status    # affiche l'adresse https://<machine>.<tailnet>.ts.net
   ```

3. Donner cette adresse à Jarvis :
   - avec le lanceur, dans `~/.jarvis/launcher.json` :
     `"public_url": "https://<machine>.<tailnet>.ts.net"` ;
   - à la main : `--public-url https://<machine>.<tailnet>.ts.net`.

   Au démarrage, le journal dit « accessible aussi par … ».
4. Dans la console Google Cloud, client OAuth de Jarvis : ajouter
   `https://<machine>.<tailnet>.ts.net/auth/callback` aux URI de
   redirection autorisées. Sans elle, la connexion depuis l'iPhone échoue
   (`redirect_uri_mismatch`).
5. Sur l'iPhone, dans Safari : ouvrir l'adresse, se connecter, puis
   Partager › « Sur l'écran d'accueil ».

## Hôtes acceptés

Jarvis refuse (421 « hôte inconnu ») toute requête dont l'en-tête `Host`
n'est pas l'un des siens — protection contre le rebinding DNS. Sont
acceptés d'office : `localhost`, toute adresse IP de bouclage, de la machine
ou des plages Tailscale (donc `http://100.x.y.z:8090` directement), l'hôte de
`public_url` et le nom de la machine (court et complet). Un nom MagicDNS
différent du nom de la machine, ou tout autre nom, s'ajoute par
`allowed_hosts` dans `launcher.json` (`--allowed-hosts`, séparés par des
virgules). Le journal de démarrage liste les noms acceptés, et chaque refus
y est noté avec l'hôte demandé.

## Recommandations

- Restreindre par les ACL Tailscale l'accès au nœud de Jarvis à tes seuls
  appareils.
- Ne pas élargir `--addr` (par exemple `0.0.0.0`) : Jarvis se fie à l'en-tête
  `Host` pour reconnaître l'adresse publique, ce qui n'est sûr que parce que
  seul un processus local (le proxy) peut lui parler.

## Limites

Recette : `docs/recette.md`, REC-11.

- La machine doit être allumée et Tailscale actif sur les deux appareils.
- Pas de mode hors ligne : aucune page n'est mise en cache sur le téléphone
  (elles contiennent des données privées).
- Pas de notifications push : sur iOS, elles demandent un service worker et
  le service de notifications d'Apple (une nouvelle sortie de données, à
  décider à part).
- L'application installée a ses propres cookies, distincts de Safari : il
  faut s'y connecter une fois.
- Le lien de secours du propriétaire pointe vers `127.0.0.1` : il ne sert
  que sur la machine, pas depuis l'iPhone (voulu).
- Import : un fichier à la fois par le sélecteur d'iOS (pas d'import d'un
  dossier entier). L'aperçu PDF peut n'afficher qu'une page dans Safari ;
  le téléchargement de l'original reste disponible.
- Un lien qui ouvre un nouvel onglet quitte l'application pour Safari.
