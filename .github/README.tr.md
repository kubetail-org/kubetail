# Kubetail

_Kubetail, Kubernetes için gerçek zamanlı bir kayıt (log) panelidir_

<a href="https://youtu.be/q9rV9gHQb4Q">
  <img width="350" alt="demo-thumbnail" src="https://github.com/user-attachments/assets/3b528e7e-5f8a-4bfd-86a1-0b70691b8a4c">
</a>

Demo: [https://www.kubetail.com/demo](https://www.kubetail.com/demo)

<a href="https://discord.gg/CmsmWAVkvX"><img src="https://img.shields.io/discord/1212031524216770650?logo=Discord&style=flat-square&logoColor=FFFFFF&labelColor=5B65F0&label=Discord&color=64B73A"></a>
[![Slack](https://img.shields.io/badge/Slack-kubetail-364954?logo=slack&labelColor=4D1C51)](https://kubernetes.slack.com/archives/C08SHG1GR37)
[![Contributor Covenant](https://img.shields.io/badge/Contributor%20Covenant-2.1-4baaaa.svg)](https://github.com/kubetail-org/.github/blob/main/CODE_OF_CONDUCT.md)
[![Contributor Resources](https://img.shields.io/badge/Contributor%20Resources-purple?style=flat-square)](https://github.com/kubetail-org)

[English](../README.md) | [简体中文](README.zh-CN.md) | [日本語](README.ja.md) | [한국어](README.ko.md) | [Deutsch](README.de.md) | [Español](README.es.md) | [Português](README.pt-BR.md) | [Français](README.fr.md) | Türkçe

## Giriş

<img src="https://github.com/user-attachments/assets/3713a774-1b3a-41f9-8e9d-9331bbf8acac" width="300" title="Kubetail">

<br>
<br>

**Kubetail**, Kubernetes için genel amaçlı bir kayıt panelidir ve çok konteynerli iş yüklerinin kayıtlarını gerçek zamanlı takip etmek üzere optimize edilmiştir. Kubetail ile bir iş yükündeki (ör. Deployment veya DaemonSet) tüm konteynerlerin kayıtlarını tek bir kronolojik zaman akışında birleştirilmiş olarak tarayıcınızda veya terminalinizde görüntüleyebilirsiniz.

Kubetail'i kullanmaya başlamanın temel yolu `kubetail` CLI aracıdır. Bu araç, masaüstünüzde yerel bir web paneli başlatabilir veya ham kayıtları doğrudan terminalinize aktarabilir. Kubetail, arka planda kümenizin Kubernetes API'sini kullanarak kayıtları doğrudan kümenizden alır; böylece kayıtlarınızı harici bir servise iletmenize gerek kalmadan kutudan çıktığı gibi çalışır. Kubetail ayrıca konteynerler başladıkça, durdukça veya değiştirildikçe kayıt akışınızı güncel tutmak için konteyner yaşam döngüsü olaylarını da Kubernetes API'niz üzerinden izler. Bu sayede kullanıcı istekleri servisler arasında geçici bir konteynerden diğerine geçerken kayıtları kesintisiz takip etmek kolaylaşır.

Hedefimiz, Kubernetes için en güçlü ve kullanıcı dostu kayıt platformunu geliştirmek ve bu konuda yardımınızı çok isteriz. Bir hata fark ederseniz veya bir öneriniz varsa lütfen bir GitHub Issue oluşturun ya da bize e-posta gönderin (hello@kubetail.com)!

## Özellikler

* Sade ve kullanımı kolay arayüz
* Kayıt mesajlarını gerçek zamanlı görüntüleme
* Kayıtları şunlara göre filtreleme:
  * İş yükü (ör. Deployment, CronJob, StatefulSet)
  * Mutlak veya göreli zaman aralığı
  * Düğüm özellikleri (ör. erişilebilirlik bölgesi, CPU mimarisi, düğüm kimliği)
  * Grep
* Kayıt mesajlarını almak için kendi Kubernetes API'nizi kullanır, böylece verileriniz asla kontrolünüzden çıkmaz (varsayılan olarak gizli)
* Birden fazla küme arasında geçiş yapma (yalnızca masaüstü)
* Her yerde çalıştırma: Masaüstü, Küme, Docker

## Hızlı Başlangıç

### Kurulum

`kubetail`'i kurmak için [Homebrew](https://brew.sh/) kullanabilirsiniz:

```console
brew install kubetail
```

<details>
  <summary>Diğer 15 seçeneği görün (ör. Krew, Snap, Winget, Ubuntu, Fedora, SUSE, Alpine, Arch, Gentoo, Nix, asdf, Chocolatey, Scoop, MacPorts)</summary>
  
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

Dilerseniz [çalıştırılabilir sürüm dosyalarından](https://github.com/kubetail-org/kubetail/releases/latest) indirebilir veya kurulum betiğimizi kullanabilirsiniz:

```console
curl -sS https://www.kubetail.com/install.sh | bash
```

[CHANGELOG.md](../CHANGELOG.md), her bileşenin sürüm notlarına bağlantı verir.

İndirdiğiniz bir dosyayı doğrulamak için [SECURITY.md](../SECURITY.md#checking-a-download-against-its-checksums) dosyasında gösterildiği gibi sürümün imzalı sağlama toplamlarıyla karşılaştırın. Sürüm anahtarları ve parmak izleri [www.kubetail.com/security/release-keys](https://www.kubetail.com/security/release-keys) adresinde listelenir.

### Kullanım

`kubetail`'i kullanmanın bazı yolları:

**1. Web panelini başlatın (grafik arayüz)**

```console
kubetail serve
```

**2. Kayıtları terminalinizde görüntüleyin**

```console
kubetail logs -f deployments/my-app
```

**3. Gelişmiş özellikleri etkinleştirin (Kubetail API'yi kurarak)**

```console
kubetail cluster install
```

**4. Yerel bir yapılandırma dosyası oluşturun**

```console
kubetail config init
```

[Komutların](https://www.kubetail.com/docs/cli#subcommands) tam listesi için dokümantasyona bakın. Kayıtlarınızı takip etmenin keyfini çıkarın!

## Her Yerde Çalıştırın

Kubetail'i masaüstünüzde çalıştırmanın yanı sıra şu ortamlarda da çalıştırabilirsiniz:

* [Küme](https://www.kubetail.com/docs/getting-started/cluster/install)
* [Docker](https://www.kubetail.com/docs/getting-started/docker)
* [Minikube](https://www.kubetail.com/docs/getting-started/cluster/install#minikube)

## Dokümantasyon

Dokümantasyonun tamamına [https://www.kubetail.com](https://www.kubetail.com/) adresinden ulaşabilirsiniz

## Yol Haritası ve Durum

Kubetail projesi için sırasıyla üst düzey planımız:

|   | Adım                                                          | Durum  |
| - | ------------------------------------------------------------- | ------ |
| 1 | Gerçek zamanlı konteyner kayıtları                            | ✅     |
| 2 | Gerçek zamanlı arama ve özenle tasarlanmış kullanıcı deneyimi | 🛠️     |
| 3 | Gerçek zamanlı sistem kayıtları (ör. systemd, k8s olayları)   | 🔲     |
| 4 | Temel özelleştirme (ör. renkler, zaman biçimleri)             | 🔲     |
| 5 | Mesaj ayrıştırma ve metrikler                                 | 🔲     |
| 6 | Geçmiş veriler (ör. kayıt arşivleri, metrik zaman serileri)   | 🔲     |
| 7 | Kubetail API ve geliştiricilere yönelik istemci kütüphaneleri | 🔲     |
| N | Dünya Barışı                                                  | 🔲     |

Bazı ek ayrıntılar:

**Gerçek zamanlı konteyner kayıtları**

Kullanıcılar, kümelerinde o anda çalışan pod'ların konteyner kayıtlarını bir web paneli üzerinden hızlı ve kolay bir şekilde görüntüleyebilir. Konteyner kayıtlarını iş yüklerine göre düzenlenmiş olarak inceleyebilir ve geçici konteynerler oluşturulup silinirken kayıt mesajlarını takip edebilirler. Ayrıca görüntüledikleri aralığı zaman damgasına göre daraltabilir ve kayıtları bölge, alt bölge ve düğüm gibi kaynak özelliklerine göre filtreleyebilirler.

**Gerçek zamanlı arama ve özenle tasarlanmış kullanıcı deneyimi**

Kullanıcılar Kubetail'i masaüstlerine ve kümelerine kolayca kurabilir. Kubetail, çalışan iş yükleri ve konteyner kayıtları gibi temel verileri almak için varsayılan olarak yalnızca Kubernetes API'sini kullanır. Daha gelişmiş işlevler isteyen kullanıcılar, kümelerine Kubetail'in özel servislerini (birlikte "Kubetail API" olarak anılan "Kubetail Cluster API" ve "Kubetail Cluster Agent") kurarak kayıt arama, kayıt dosyası boyutları ve son olay zaman damgaları gibi özelliklere erişebilir. Kubetail API'yi kurma, yükseltme ve kaldırma deneyiminin tamamı özenle tasarlanmıştır ve kullanıcılar Kubetail web paneli ile CLI aracını kullanarak kayıtlarını tarayıcıda ve terminalde eşit derecede güçlü araçlarla görüntüleyebilir.

**Gerçek zamanlı sistem kayıtları**

Kubetail API'yi kuran kullanıcılar, düğüm düzeyindeki kayıtlarına (ör. systemd) ve küme düzeyindeki kayıtlarına (ör. Kubernetes olayları) anında erişir ve bunları, konteyner kayıtlarını CPU kullanımı, bellek kullanımı ve disk alanı gibi diğer sistem bilgileriyle birlikte gösteren bütünleşik bir arayüzde görüntüler. Sistem kayıtları, diğer kayıtlarla aynı birleştirilmiş zaman akışında gerçek zamanlı olarak görüntülenebilir. Kullanıcılar sistem kayıtlarını zaman damgasına ve kaynak özelliklerine göre filtreleyebilir.

**Temel özelleştirme**

Kullanıcılar, kullanıcı ayarlarını değiştirerek web paneli ve CLI aracındaki Kubetail deneyimlerini tamamen özelleştirebilir. Kullanıcı ayarları, bir yapılandırma dosyası üzerinden elle veya panelin kullanıcı arayüzünden değiştirilebilir. Bu deneyim özenle tasarlanmıştır ve kullanıcı ayarlarını ekleyen, kaldıran veya değiştiren yükseltmelerde bile sorunsuz çalışır. Kullanıcılar ayarlarını birden fazla cihaz arasında eşitleyebilir.

## Geliştirme

### Depo Yapısı

Bu monorepo'da her bileşen için bir klasör bulunur:

* [apps/web](../apps/web): Dashboard UI, bir React tek sayfa uygulaması
* [dashboard](../dashboard): Dashboard arka ucu; kullanıcı arayüzünü ve Kubernetes API'si üzerinden bir GraphQL API'si sunar
* [cli](../cli): `kubetail` CLI
* [cluster/api](../cluster/api): Cluster API; küme içinde çalışan ve kayıtları Cluster Agent'lar üzerinden okuyan bir GraphQL sunucusu
* [cluster/agent](../cluster/agent): her düğümde çalışan Cluster Agent'ı ([cluster_agent](../cluster/agent/cluster_agent)) ve onun kullandığı kayıt dosyası okuyucusunu ([rgkl](../cluster/agent/rgkl)) içeren bir Rust çalışma alanı
* [apps/desktop](../apps/desktop): Kubetail Desktop, bir Tauri uygulaması
* [local-server](../local-server): Local-Server; Kubetail Desktop'ın kullanıcının makinesinde çalıştırdığı bir GraphQL sunucusu
* [apps/mobile](../apps/mobile): mobil uygulama için ayrılmış yer

Ayrıca şu ortak klasörler bulunur:

* [libs/go-common](../libs/go-common): diğer Go bileşenlerinin içe aktardığı Go paketleri
* [libs/proto](../libs/proto): Cluster API ile Cluster Agent arasındaki gRPC sözleşmesi
* [libs/graphql](../libs/graphql): her GraphQL sunucusunun şeması, `libs/graphql/<server>/` içinde
* [go.work](../go.work): `cli`, `dashboard`, `cluster/api` ve `libs/go-common` modüllerinin Go çalışma alanı
* [config/default](../config/default): her bileşenin belgelenmiş varsayılan yapılandırma dosyası
* [e2e](../e2e): bir kind kümesine karşı çalıştırılan, Python ile yazılmış uçtan uca testler
* [tools](../tools): CI'ın çalıştırdığı Go araçları, kendilerine ait bir modülde
* [docs/adr](../docs/adr): tasarımın neden bu şekilde olduğunu açıklayan Architecture Decision Record'lar

Hangi klasörden başlayacağınızı [CONTRIBUTING.md](../CONTRIBUTING.md#quick-reference) açıklar.

### Geliştirme Ortamının Kurulumu

#### Bağımlılıklar

* [Go](https://go.dev/) 1.27
* [Node.js](https://nodejs.org/) 26 ve [pnpm](https://pnpm.io/)
* [Tilt](https://tilt.dev/)
* [Tilt ile uyumlu bir küme](https://docs.tilt.dev/choosing_clusters.html) (ör. [minikube](https://minikube.sigs.k8s.io/docs/), [kind](https://kind.sigs.k8s.io/docs/user/quick-start/), [docker-desktop](https://docs.tilt.dev/choosing_clusters.html#docker-for-desktop))
* [ctlptl](https://github.com/tilt-dev/ctlptl) (isteğe bağlı)

CI, Go ve Node.js sürümlerini [.github/actions/setup-environment/action.yml](actions/setup-environment/action.yml) dosyasında tam olarak sabitler. `make`, CLI'dan önce kullanıcı arayüzünü derlediği için Go'nun yanı sıra Node.js ve pnpm de gerektirir.

#### Sonraki adımlar

1. [Tilt ile uyumlu](https://docs.tilt.dev/choosing_clusters.html) bir Kubernetes geliştirme kümesi oluşturun:

```console
# minikube
ctlptl apply -f hack/ctlptl/minikube.yaml

# kind
ctlptl apply -f hack/ctlptl/kind.yaml

# docker-desktop
ctlptl apply -f hack/ctlptl/docker-desktop.yaml
```

2. Geliştirme ortamını başlatın:

```console
tilt up
```

3. Dashboard sunucusunu başlatın:

```console
cd dashboard
go run cmd/main.go -c hack/config.yaml
```

Sunucu 4000 numaralı bağlantı noktasını dinler. Kullanıcı arayüzünü ancak `make build-dashboard-ui` komutu bir derlemeyi `dashboard/website/` klasörüne kopyaladıktan sonra sunar; o zamana kadar tüm sayfa yolları 404 döndürür ve kullanıcı arayüzüne bir sonraki adımdaki geliştirme sunucusu üzerinden erişirsiniz.

4. Dashboard UI'ı yerel olarak çalıştırın:

```console
cd apps/web
pnpm install
pnpm dev
```

Artık panele [http://localhost:5173](http://localhost:5173) adresinden erişebilirsiniz. Geliştirme sunucusu, API isteklerini 4000 numaralı bağlantı noktasındaki Dashboard sunucusuna yönlendirir.

<details>
  <summary><h3>Rust ile Geliştirme (İsteğe Bağlı)</h3></summary>
  
  Geliştirme ortamı, Rust tabanlı cluster-agent için varsayılan olarak önceden derlenmiş bir görüntü (image) kullanır. Rust kodu üzerinde çalışıyorsanız `KUBETAIL_RUST_DEV_MODE` ortam değişkeniyle, Rust kodunu derleyip çalıştırılabilir dosyayı kümeye eşitleyen bir geliştirme modunu etkinleştirebilirsiniz. İki mod vardır:

  | Mod      | Açıklama                                                                                                                      |
  | -------- | ----------------------------------------------------------------------------------------------------------------------------- |
  | `docker` | Rust kodunu bir Docker konteyneri içinde derler. Yerel Rust araç zinciri gerekmez.                                           |
  | `local`  | Rust kodunu çapraz derlemeyle kendi makinenizde derler. Yeniden derlemeler daha hızlıdır, ancak yerel kurulum gerektirir.     |

  #### Docker modu

  Docker modunu kullanmak için Tilt'i `KUBETAIL_RUST_DEV_MODE` ortam değişkenini `docker` olarak ayarlayarak çalıştırın:

  ```console
  KUBETAIL_RUST_DEV_MODE=docker tilt up
  ```

  #### Yerel mod

  Yerel mod ek bağımlılıklar ve kurulum gerektirir, ancak daha hızlı yeniden derleme sağlar.

  ##### Bağımlılıklar

  * [rustup](https://rustup.rs)
  * [protobuf](https://protobuf.dev/installation/)

  ##### Kurulum

  Önce mimariniz için gereken Rust hedefini kurun:

  ```console
  # x86_64
  rustup target add x86_64-unknown-linux-musl

  # aarch64
  rustup target add aarch64-unknown-linux-musl
  ```

  Ardından Rust çapraz derleyicisinin gerektirdiği araçları kurun:

  ```console
  # macOS (Homebrew)
  brew install FiloSottile/musl-cross/musl-cross

  # Linux (Ubuntu)
  apt-get install musl-tools
  ```

  macOS'ta `~/.cargo/config.toml` dosyanıza şunları ekleyin:

  ```
  [target.x86_64-unknown-linux-musl]
  linker = "x86_64-linux-musl-gcc"

  [target.aarch64-unknown-linux-musl]
  linker = "aarch64-linux-musl-gcc"
  ```

  Son olarak Tilt'i `KUBETAIL_RUST_DEV_MODE` ortam değişkenini `local` olarak ayarlayarak çalıştırın:

  ```console
  KUBETAIL_RUST_DEV_MODE=local tilt up
  ```
</details>

### Kontroller

[CONTRIBUTING.md](../CONTRIBUTING.md), bir değişikliğin nasıl test edileceğini ve nasıl pull request açılacağını açıklar. Her bileşenin README dosyasında, çalışırken ve değişikliğinizi göndermeden önce neleri çalıştırmanız gerektiğini anlatan bir *Checks* bölümü bulunur (örneğin [dashboard/README.md](../dashboard/README.md#checks)). CI, kontrollerin tamamını her platformda çalıştırır; değişikliğinizi gönderdikten sonra pull request'in kontrollerini izleyin ve başarısız olanları düzeltin. `make vet-<area>`, `test-<area>` ve `cover-<area>`, değişikliğinizin etkilediği kısımları kontrol eder; `FULL=1` ise CI'da olduğu gibi kontrolün tamamını çalıştırır. Birden fazla make hedefini tek bir `make -j -O` komutuyla çalıştırın; bunun için GNU Make 4 veya üzeri gerekir (macOS 3.81 ile gelir). `node_modules` yeni kurulduysa önce tek bir web veya desktop hedefini tek başına çalıştırın. `FULL=1`'i yalnızca bir CI hatasını yeniden üretmek için kullanın: desktop kontrollerinin tamamı ve `make test-e2e` dakikalar sürer.

Bir yerdeki değişiklik başka bir bileşeni bozabilir. Şunları da çalıştırın:

| Değişiklik yapılan yer | Ayrıca çalıştırın |
|---|---|
| `libs/go-common/` | `make test-cli test-cluster-api` |
| `libs/graphql/*/schema.graphqls` | `make generate`, `make vet-web` |
| `libs/proto/` | `make generate`, Go ve Rust kontrolleri |
| Local-Server'ın `proto/` klasörü veya GraphQL şeması | `make generate-desktop`, ardından `make vet-desktop test-desktop` |
| bir `Dockerfile` veya araç zinciri sürümü | `make lint-repo-toolchains lint-repo-digests` |
| `.github/` veya diğer YAML dosyaları | `make lint-repo-yaml` |
| `scripts/`, `apps/desktop/scripts/` | `make lint-repo-sh test-repo` ve `stress.go` için `make test-tools` |
| `tools/` | `make lint-tools vet-tools test-tools` ve `designsync` veya `securitymodel` için `make lint-desktop-shared` |
| Markdown | `make lint-repo-md` |
| `config/`, `hack/` | CI bunlar için kod işi çalıştırmaz: çalıştırdığınız kontrolleri pull request'te belirtin |

`make help` tüm hedefleri listeler.

## Derleme

### CLI Aracı

Kubetail CLI aracının çalıştırılabilir dosyasını (`kubetail`) derlemek için aşağıdaki komutu çalıştırın:

```console
make
```

Derleme tamamlandığında çalıştırılabilir dosyayı yerel `bin/` dizininde bulabilirsiniz.

### Dashboard

Kubetail Dashboard sunucusunun üretim ortamı dağıtımına yönelik bir docker görüntüsü (image) oluşturmak için aşağıdaki komutu çalıştırın:

```console
docker build -f dashboard/Dockerfile -t kubetail-dashboard:latest .
```

### Cluster API

Kubetail Cluster API sunucusunun üretim ortamı dağıtımına yönelik bir docker görüntüsü (image) oluşturmak için aşağıdaki komutu çalıştırın:

```console
docker build -f cluster/api/Dockerfile -t kubetail-cluster-api:latest .
```

### Cluster Agent

Kubetail Cluster Agent'ın üretim ortamı dağıtımına yönelik bir docker görüntüsü (image) oluşturmak için aşağıdaki komutu çalıştırın:

```console
docker build -f cluster/agent/Dockerfile -t kubetail-cluster-agent:latest .
```

## Katkıda Bulunun

Kubernetes için en **kullanıcı dostu**, **uygun maliyetli** ve **güvenli** kayıt platformunu geliştiriyoruz ve katkılarınızı bekliyoruz! Şu alanlarda yardımcı olabilirsiniz:

* UI/UX tasarımı
* React ile ön uç geliştirme
* Sorun bildirme ve özellik önerme

Bize hello@kubetail.com adresinden ulaşabilir, [Discord sunucumuza](https://discord.gg/CmsmWAVkvX) veya [Slack kanalımıza](https://join.slack.com/t/kubetail/shared_invite/zt-2cq01cbm8-e1kbLT3EmcLPpHSeoFYm1w) katılabilirsiniz.
