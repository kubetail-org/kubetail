# Kubetail

_Kubetail est un tableau de bord de logs en temps réel pour Kubernetes_

<a href="https://youtu.be/q9rV9gHQb4Q">
  <img width="350" alt="demo-thumbnail" src="https://github.com/user-attachments/assets/3b528e7e-5f8a-4bfd-86a1-0b70691b8a4c">
</a>

Démo: [https://www.kubetail.com/demo](https://www.kubetail.com/demo)

<a href="https://discord.gg/CmsmWAVkvX"><img src="https://img.shields.io/discord/1212031524216770650?logo=Discord&style=flat-square&logoColor=FFFFFF&labelColor=5B65F0&label=Discord&color=64B73A"></a>
[![Slack](https://img.shields.io/badge/Slack-kubetail-364954?logo=slack&labelColor=4D1C51)](https://kubernetes.slack.com/archives/C08SHG1GR37)
[![Contributor Covenant](https://img.shields.io/badge/Contributor%20Covenant-2.1-4baaaa.svg)](https://github.com/kubetail-org/.github/blob/main/CODE_OF_CONDUCT.md)
[![Contributor Resources](https://img.shields.io/badge/Contributor%20Resources-purple?style=flat-square)](https://github.com/kubetail-org)

[English](../README.md) | [简体中文](README.zh-CN.md) | [日本語](README.ja.md) | [한국어](README.ko.md) | [Deutsch](README.de.md) | [Español](README.es.md) | [Português](README.pt-BR.md) | Français | [Türkçe](README.tr.md)

## Introduction

<img src="https://github.com/user-attachments/assets/3713a774-1b3a-41f9-8e9d-9331bbf8acac" width="300" title="Kubetail">

<br>
<br>

**Kubetail** est un tableau de bord de logs généraliste pour Kubernetes, optimisé pour suivre en temps réel les logs de workloads multi-conteneurs. Avec Kubetail, vous pouvez consulter les logs de tous les conteneurs d'un workload (par exemple un Deployment ou un DaemonSet) fusionnés dans une seule timeline chronologique, accessible depuis votre navigateur ou votre terminal.

Le point d'entrée principal de Kubetail est l'outil CLI `kubetail`, qui peut lancer un tableau de bord web local sur votre poste ou diffuser directement des logs bruts dans votre terminal. En interne, Kubetail utilise l'API Kubernetes de votre cluster pour récupérer les logs directement depuis le cluster, ce qui lui permet de fonctionner immédiatement sans devoir envoyer vos logs vers un service externe. Kubetail utilise aussi l'API Kubernetes pour suivre les événements du cycle de vie des conteneurs et garder la timeline synchronisée lorsque des conteneurs démarrent, s'arrêtent ou sont remplacés. Cela permet de suivre les logs sans interruption lorsque des requêtes utilisateur passent d'un conteneur éphémère à un autre entre plusieurs services.

Notre objectif est de construire la plateforme de logging Kubernetes la plus puissante et la plus simple à utiliser, et nous aimerions beaucoup votre aide. Si vous remarquez un bug ou avez une suggestion, merci de créer une GitHub Issue ou de nous envoyer un email à hello@kubetail.com.

## Fonctionnalités

* Interface claire et facile à utiliser
* Affichage des messages de log en temps réel
* Filtrage des logs par:
  * Workload (par exemple Deployment, CronJob, StatefulSet)
  * Plage de temps absolue ou relative
  * Propriétés du node (par exemple zone de disponibilité, architecture CPU, ID du node)
  * Grep
* Utilise votre API Kubernetes pour récupérer les logs, les données ne quittent donc jamais votre contrôle (privé par défaut)
* Bascule entre plusieurs clusters (desktop uniquement)
* Exécution partout: Desktop, Cluster, Docker

## Démarrage rapide

### Installation

Pour installer `kubetail`, vous pouvez utiliser [Homebrew](https://brew.sh/):

```console
brew install kubetail
```

<details>
  <summary>Voir 15 autres options (par exemple Krew, Snap, Winget, Ubuntu, Fedora, SUSE, Alpine, Arch, Gentoo, Nix, asdf, Chocolatey, Scoop, MacPorts)</summary>
  
  ```console
  # Krew
  kubectl krew install kubetail

  # Snap
  sudo snap install kubetail

  # Winget
  winget install kubetail
  
  # Chocolatey
  choco install kubetail

  # Scoop
  scoop install kubetail

  # MacPorts
  sudo port install kubetail

  # Ubuntu/Mint (apt)
  sudo add-apt-repository ppa:kubetail/kubetail
  sudo apt update && sudo apt install kubetail-cli

  # Fedora/CentOS/RHEL/Amazonlinux/Mageia (copr)
  dnf copr enable kubetail/kubetail
  dnf install kubetail

  # SUSE (zypper)
  zypper addrepo 'https://download.opensuse.org/repositories/home:/kubetail/$releasever/' kubetail
  zypper refresh && zypper install kubetail-cli

  # Alpine (apk)
  apk add kubetail --repository=https://dl-cdn.alpinelinux.org/alpine/edge/testing

  # Arch Linux (AUR)
  yay -S --noconfirm kubetail-cli

  # Gentoo (GURU)
  ACCEPT_KEYWORDS="~$(portageq envvar ARCH)" emerge dev-util/kubetail

  # Nix (Flake)
  nix profile add github:kubetail-org/kubetail-nix

  # Nix (Classic)
  nix-env -i -f https://github.com/kubetail-org/kubetail-nix/archive/refs/heads/main.tar.gz

  # asdf
  asdf plugin add kubetail https://github.com/kubetail-org/asdf-kubetail.git
  asdf install kubetail latest
  ```
</details>

Si vous préférez, vous pouvez aussi le télécharger depuis les [binaires de release](https://github.com/kubetail-org/kubetail/releases/latest) ou utiliser notre script d'installation:

```console
curl -sS https://www.kubetail.com/install.sh | bash
```

### Utilisation

Voici quelques façons d'utiliser `kubetail`:

**1. Démarrez le tableau de bord web (GUI)**

```console
kubetail serve
```

**2. Affichez les logs dans votre terminal**

```console
kubetail logs -f deployments/my-app
```

**3. Activez les fonctionnalités avancées (en installant l'API Kubetail)**

```console
kubetail cluster install
```

**4. Initialisez un fichier de configuration local**

```console
kubetail config init
```

Consultez la documentation pour la liste complète des [commands](https://www.kubetail.com/docs/cli#subcommands). Bon tail de vos logs.

## Exécution partout

En plus d'exécuter Kubetail sur votre poste, vous pouvez aussi l'exécuter dans ces environnements:

* [Cluster](https://www.kubetail.com/docs/getting-started/cluster/install)
* [Docker](https://www.kubetail.com/docs/getting-started/docker)
* [Minikube](https://www.kubetail.com/docs/getting-started/cluster/install#minikube)

## Documentation

Consultez notre documentation complète sur [https://www.kubetail.com](https://www.kubetail.com/).

## Feuille de route et statut

Voici notre plan de haut niveau pour le projet Kubetail, dans l'ordre:

|   | Étape                                                 | Statut |
| - | ----------------------------------------------------- | ------ |
| 1 | Logs de conteneurs en temps réel                      | ✅     |
| 2 | Recherche en temps réel et expérience utilisateur aboutie | 🛠️ |
| 3 | Logs système en temps réel (par exemple systemd, k8s events) | 🔲 |
| 4 | Personnalisation de base (par exemple couleurs, formats horaires) | 🔲 |
| 5 | Analyse des messages et métriques                     | 🔲     |
| 6 | Données historiques (par exemple archives de logs, séries temporelles de métriques) | 🔲 |
| 7 | API Kubetail et bibliothèques clientes pour les développeurs | 🔲 |
| N | Paix dans le monde                                    | 🔲     |

Voici quelques détails supplémentaires:

**Logs de conteneurs en temps réel**

Les utilisateurs peuvent consulter rapidement et facilement les logs des conteneurs des pods actuellement en cours d'exécution dans leurs clusters via un tableau de bord web. Ils peuvent voir les logs organisés par workload et suivre les messages lorsqu'un conteneur éphémère est créé puis supprimé. Ils peuvent aussi restreindre la fenêtre d'affichage par horodatage et filtrer les logs selon des propriétés de source comme la région, la zone ou le node.

**Recherche en temps réel et expérience utilisateur aboutie**

Les utilisateurs peuvent installer Kubetail facilement sur leur poste et dans leurs clusters. Par défaut, Kubetail utilise uniquement l'API Kubernetes pour récupérer des données de base comme les workloads en cours d'exécution et les logs de conteneurs. Si un utilisateur souhaite des fonctionnalités plus avancées, il peut installer des services Kubetail spécifiques dans son cluster (c'est-à-dire "Kubetail Cluster API" et "Kubetail Cluster Agent", appelés collectivement la "Kubetail API") et accéder à des fonctionnalités comme la recherche dans les logs, la taille des fichiers de logs et les horodatages du dernier événement. L'expérience complète d'installation, de mise à niveau et de désinstallation de la Kubetail API est très soignée, et les utilisateurs peuvent consulter leurs logs avec des outils tout aussi puissants dans le navigateur et dans le terminal via le tableau de bord web Kubetail et l'outil CLI.

**Logs système en temps réel**

Les utilisateurs qui installent la Kubetail API obtiennent un accès immédiat à leurs logs au niveau du node (par exemple systemd) et du cluster (par exemple Kubernetes events), visibles dans une interface intégrée qui replace les logs de conteneurs dans le contexte d'autres informations système comme l'utilisation CPU, l'utilisation mémoire et l'espace disque. Les logs système sont visibles en temps réel, dans la même timeline fusionnée que les autres logs. Les utilisateurs peuvent filtrer les logs système par horodatage et par propriétés de source.

**Personnalisation de base**

Les utilisateurs pourront personnaliser complètement leur expérience Kubetail via leurs paramètres utilisateur lorsqu'ils utilisent le tableau de bord web et l'outil CLI. Ces paramètres pourront être modifiés à la main dans un fichier de configuration ou via l'interface du dashboard. L'expérience sera très soignée et fonctionnera de façon fluide lors des mises à niveau qui ajoutent, suppriment ou modifient des paramètres utilisateur. Les utilisateurs auront aussi la possibilité de synchroniser leurs paramètres entre plusieurs appareils.

## Développement

### Structure du dépôt

Ce monorepo a un dossier par composant:

* [apps/web](../apps/web): la Dashboard UI, une application React monopage
* [dashboard](../dashboard): le backend du Dashboard, qui sert l'UI et une API GraphQL au-dessus de l'API Kubernetes
* [cli](../cli): la CLI `kubetail`
* [cluster/api](../cluster/api): la Cluster API, un serveur GraphQL dans le cluster qui lit les logs via les Cluster Agents
* [cluster/agent](../cluster/agent): un workspace Rust avec le Cluster Agent ([cluster_agent](../cluster/agent/cluster_agent)), qui tourne sur chaque nœud, et le lecteur de fichiers de log qu'il intègre ([rgkl](../cluster/agent/rgkl))
* [apps/desktop](../apps/desktop) et [apps/mobile](../apps/mobile): emplacements réservés aux applications desktop et mobile

Et ces dossiers partagés:

* [libs/go-common](../libs/go-common): les packages Go qu'importent les autres composants Go
* [libs/proto](../libs/proto): le contrat gRPC entre la Cluster API et le Cluster Agent
* [libs/graphql](../libs/graphql): le schéma de chaque serveur GraphQL, dans `libs/graphql/<server>/`
* [go.work](../go.work): le workspace Go de `cli`, `dashboard`, `cluster/api` et `libs/go-common`
* [config/default](../config/default): le fichier de configuration par défaut, documenté, de chaque composant
* [e2e](../e2e): les tests end-to-end en Python, exécutés sur un cluster kind
* [tools](../tools): les outils Go que la CI exécute, dans un module à part
* [docs/adr](../docs/adr): les Architecture Decision Records, qui expliquent pourquoi la conception est ce qu'elle est

[CONTRIBUTING.md](../CONTRIBUTING.md#quick-reference) indique par quel dossier commencer.

### Mise en place de l'environnement de développement

#### Dépendances

* [Go](https://go.dev/) 1.27
* [Node.js](https://nodejs.org/) 26 et [pnpm](https://pnpm.io/)
* [Tilt](https://tilt.dev/)
* [Cluster compatible avec Tilt](https://docs.tilt.dev/choosing_clusters.html) (par exemple [minikube](https://minikube.sigs.k8s.io/docs/), [kind](https://kind.sigs.k8s.io/docs/user/quick-start/), [docker-desktop](https://docs.tilt.dev/choosing_clusters.html#docker-for-desktop))
* [ctlptl](https://github.com/tilt-dev/ctlptl) (optionnel)

La CI fixe les versions exactes de Go et Node.js dans [.github/actions/setup-environment/action.yml](actions/setup-environment/action.yml). `make` a besoin de Node.js et pnpm en plus de Go, car il construit l'UI avant la CLI.

#### Étapes suivantes

1. Créez un cluster de développement Kubernetes [compatible avec Tilt](https://docs.tilt.dev/choosing_clusters.html):

```console
# minikube
ctlptl apply -f hack/ctlptl/minikube.yaml

# kind
ctlptl apply -f hack/ctlptl/kind.yaml

# docker-desktop
ctlptl apply -f hack/ctlptl/docker-desktop.yaml
```

2. Démarrez l'environnement de développement:

```console
tilt up
```

3. Démarrez le serveur Dashboard:

```console
cd dashboard
go run cmd/main.go -c hack/config.yaml
```

Le serveur écoute sur le port 4000. Il ne sert l'UI qu'après que `make build-dashboard-ui` a copié un build dans `dashboard/website/`; jusque-là, chaque route de page répond 404, et vous accédez à l'UI via le serveur de dev de l'étape suivante.

4. Lancez la Dashboard UI localement:

```console
cd apps/web
pnpm install
pnpm dev
```

Vous pouvez maintenant accéder au dashboard sur [http://localhost:5173](http://localhost:5173). Le serveur de dev transmet les requêtes d'API au serveur du Dashboard sur le port 4000.

<details>
  <summary><h3>Développement Rust (optionnel)</h3></summary>
  
  Par défaut, l'environnement de développement utilise une image pré-construite pour le cluster-agent basé sur Rust. Si vous travaillez sur le code Rust, vous pouvez utiliser la variable d'environnement `KUBETAIL_RUST_DEV_MODE` pour activer un mode de développement qui compile le code Rust et synchronise le binaire dans le cluster. Deux modes sont disponibles:

  | Mode     | Description                                                                                                               |
  | -------- | ------------------------------------------------------------------------------------------------------------------------- |
  | `docker` | Compile le code Rust dans un conteneur Docker. Aucune toolchain Rust locale requise.                                      |
  | `local`  | Compile le code Rust sur votre machine via la compilation croisée. Recompilations plus rapides mais nécessite une configuration locale. |

  #### Mode Docker

  Pour utiliser le mode Docker, lancez Tilt avec la variable d'environnement `KUBETAIL_RUST_DEV_MODE` définie sur `docker`:

  ```console
  KUBETAIL_RUST_DEV_MODE=docker tilt up
  ```

  #### Mode local

  Le mode local nécessite des dépendances et une configuration supplémentaires mais offre des recompilations plus rapides.

  ##### Dépendances

  * [rustup](https://rustup.rs)
  * [protobuf](https://protobuf.dev/installation/)

  ##### Configuration

  Installez d'abord la cible Rust nécessaire à votre architecture:

  ```console
  # x86_64
  rustup target add x86_64-unknown-linux-musl

  # aarch64
  rustup target add aarch64-unknown-linux-musl
  ```

  Ensuite, installez les outils nécessaires au compilateur croisé Rust:

  ```console
  # macOS (Homebrew)
  brew install FiloSottile/musl-cross/musl-cross

  # Linux (Ubuntu)
  apt-get install musl-tools
  ```

  Sur macOS, ajoutez ceci à votre fichier `~/.cargo/config.toml`:

  ```
  [target.x86_64-unknown-linux-musl]
  linker = "x86_64-linux-musl-gcc"

  [target.aarch64-unknown-linux-musl]
  linker = "aarch64-linux-musl-gcc"
  ```

  Enfin, lancez Tilt avec la variable d'environnement `KUBETAIL_RUST_DEV_MODE` définie sur `local`:

  ```console
  KUBETAIL_RUST_DEV_MODE=local tilt up
  ```
</details>

### Vérifications

[CONTRIBUTING.md](../CONTRIBUTING.md) décrit comment tester une modification et ouvrir une pull request. Le README de chaque composant a une section *Checks* (par exemple [dashboard/README.md](../dashboard/README.md#checks)): ce qu'il faut lancer pendant le travail, et avant d'ouvrir une pull request. La CI lance toutes les vérifications sur toutes les plateformes.

Une modification à un endroit peut casser un autre composant. Lancez aussi:

| Une modification de | Lancez aussi |
|---|---|
| `libs/go-common/` | `make test-cli test-cluster-api` |
| `libs/graphql/*/schema.graphqls` | `make generate`, `make vet-web` |
| `libs/proto/` | `make generate`, les vérifications Go et Rust |
| un `Dockerfile` ou une version de toolchain | `make lint-repo-toolchains lint-repo-digests` |
| `.github/` ou un autre YAML | `make lint-repo-yaml` |
| `scripts/` | `make lint-repo-sh test-repo` |
| `tools/` | `cd tools && gofmt -l . && go vet ./... && go test ./...` |
| Markdown | `make lint-repo-md` |
| `config/`, `hack/` | La CI ne lance aucun job de code pour ces chemins: indiquez dans la pull request les vérifications lancées |

`make help` liste toutes les cibles.

## Build

### Outil CLI

Pour compiler l'exécutable de l'outil CLI Kubetail (`kubetail`), exécutez la commande suivante:

```console
make
```

Une fois la compilation terminée, vous trouverez l'exécutable dans le répertoire local `bin/`.

### Dashboard

Pour construire une image Docker pour un déploiement de production du serveur Kubetail Dashboard, exécutez la commande suivante:

```console
docker build -f dashboard/Dockerfile -t kubetail-dashboard:latest .
```

### Cluster API

Pour construire une image Docker pour un déploiement de production du serveur Kubetail Cluster API, exécutez la commande suivante:

```console
docker build -f cluster/api/Dockerfile -t kubetail-cluster-api:latest .
```

### Cluster Agent

Pour construire une image Docker pour un déploiement de production du Kubetail Cluster Agent, exécutez la commande suivante:

```console
docker build -f cluster/agent/Dockerfile -t kubetail-cluster-agent:latest .
```

## Participer

Nous construisons la plateforme de logging pour Kubernetes la plus **simple à utiliser**, la plus **économique** et la plus **secure**, et nous aimerions beaucoup vos contributions. Voici comment vous pouvez aider:

* Design UI/UX
* Développement frontend React
* Signaler des problèmes et proposer des fonctionnalités

Contactez-nous à hello@kubetail.com, ou rejoignez notre [serveur Discord](https://discord.gg/CmsmWAVkvX) ou notre [canal Slack](https://join.slack.com/t/kubetail/shared_invite/zt-2cq01cbm8-e1kbLT3EmcLPpHSeoFYm1w).
