# kernmd için etkileşimli LLM kurulum kılavuzu

[English](llm-install.md) · **Türkçe**

Kullanıcı `kernmd`'yi kurmanı, yapılandırmanı veya mevcut Markdown ya da Obsidian klasörüne bağlamanı istediğinde bu adımları uygula.

## Kural 0: Ortamı tara, sonra sor

Dosya düzenlemeden, binary kurmadan veya yapay zeka istemcilerini bağlamadan önce iki adım uygula:

1. Sistemde tek satırlık salt okunur denetim yap:
   ```bash
   uname -sm && command -v go node docker curl sha256sum || true
   ```
2. Aşağıdaki 5 seçeneği tek bir kısa soru listesinde kullanıcıya sor (etkileşimli soru aracın varsa onu kullan, yoksa önerilen seçeneği işaretleyerek numaralı liste gönder):

| Soru | Seçenekler |
|---|---|
| **1. Kurulum yöntemi** | **a) Hazır sürüm binary'si + SHA-256 doğrulama** *(Sürüm varsa önerilen)* <br> **b) Kaynaktan derleme** (`Go 1.27+` ve `Node.js 22+` ile `make build`) <br> **c) Docker Compose** (`7474` portundan konteyner sunucusu) |
| **2. Çalışma kipi** | **a) Yerel masaüstü** (`kernmd serve --local`, `127.0.0.1:7474` adresi, token yok) *(Tek kullanıcı için önerilen)* <br> **b) Sunucu kipi** (`kernmd serve --listen :7474`, `read`/`readwrite` token'ları, isteğe bağlı `systemd` veya Docker) |
| **3. Kasa** | **a) Mevcut Markdown / Obsidian klasörü** (olduğu yerde dizinlenir, kasa içine dosya yazılmaz) <br> **b) Yeni boş kasa** (`kernmd init <yol>`) <br> **c) Demo kasa** (`kernmd init <yol> --demo`, örnek `wiki/`, `tasks/`, `raw/`, `decisions/` oluşturur) |
| **4. Arama ve gömüler** | **a) Yalnız yerel FTS5 (`none`)** (API anahtarı gerekmez, anında çevrimdışı başlar) *(Önerilen)* <br> **b) Yerel Ollama (`ollama`)** (yoğun anlamsal + RRF hibrit arama; özel notlar da yerelde gömülebilir) <br> **c) OpenAI uyumlu / OpenRouter (`openai`)** (uzak gömüler; `visibility: private` notları ve hassas klasörler yalnızca FTS5'te kalır) |
| **5. Yapay zeka istemcileri (çoklu seçim, isteğe bağlı)** | `claude` (Claude Code), `codex` (OpenAI Codex), `agy` (Antigravity), `omp`, Atla |

Kullanıcı yanıt vermeden hiçbir şey değiştirme.

## Güvenlik sınırları

- **Kasayı temiz tut:** `--state-dir` yolunu asla `--vault` içine verme. `kernmd`, `index.sqlite`, `config.yaml`, `receipts/` ve `registry.json` dosyalarını kasanın dışında (`~/.local/share/kernmd/` altında) tutar.
- **Gizli değerler ortam değişkeninde durur:** Kasa içindeki Markdown dosyalarına veya Git geçmişine API anahtarı ya da Bearer token yazma. Her zaman ortam değişkeni (`KERNMD_EMBED_API_KEY`, `KERNMD_READ_TOKEN`, `KERNMD_WRITE_TOKEN`) kullan.
- **İstemci kurulumunda önce ön izleme:** `kernmd clients install <istemci> --vault <yol>` komutunu her zaman önce `--apply` **olmadan** çalıştır. Planlanan değişiklikleri ve `.bak` yedek yollarını kullanıcıya gösterip onay aldıktan sonra `--apply` geç.

---

## Adım 1: `kernmd` kurulumu

### Seçenek 1a: Hazır sürüm binary'si (SHA-256 doğrulamalı)

`uname -sm` çıktısını eşle (`Linux x86_64` -> `linux_amd64`, `Linux aarch64` -> `linux_arm64`, `Darwin arm64` -> `darwin_arm64`, `Darwin x86_64` -> `darwin_amd64`):

```bash
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)
case "$ARCH" in
  x86_64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
esac

TAG=$(curl -fsSL https://api.github.com/repos/omertahaoztop/kernmd/releases/latest | grep -oE '"tag_name":\s*"[^"]+"' | cut -d'"' -f4)
VER="${TAG#v}"
ARCHIVE="kernmd_${VER}_${OS}_${ARCH}.tar.gz"

mkdir -p /tmp/kernmd-install
curl -fsSL -o "/tmp/kernmd-install/${ARCHIVE}" "https://github.com/omertahaoztop/kernmd/releases/download/${TAG}/${ARCHIVE}"
curl -fsSL -o /tmp/kernmd-install/checksums.txt "https://github.com/omertahaoztop/kernmd/releases/download/${TAG}/checksums.txt"

(cd /tmp/kernmd-install && grep " ${ARCHIVE}\$" checksums.txt | sha256sum -c -)
tar -xzf "/tmp/kernmd-install/${ARCHIVE}" -C /tmp/kernmd-install kernmd

# sudo gerektirmeden ~/.local/bin içine kur (veya /usr/local/bin)
mkdir -p ~/.local/bin
install -m 0755 /tmp/kernmd-install/kernmd ~/.local/bin/kernmd
```

Henüz bir GitHub sürümü yoksa (`TAG` boşsa) kullanıcıya bildirip Seçenek 1b (kaynaktan derleme) veya 1c'ye (Docker) geç.

### Seçenek 1b: Kaynaktan derleme

Go 1.27+ ve Node.js 22+ gerekir:

```bash
git clone https://github.com/omertahaoztop/kernmd.git
cd kernmd
make build
mkdir -p ~/.local/bin
install -m 0755 bin/kernmd ~/.local/bin/kernmd
```

### Seçenek 1c: Docker Compose

Konteyner root olmayan UID/GID `10001` ile çalışır. Bağlanan kasa klasörünün `10001:10001` kullanıcısına yazılabilir olması gerekir:

```bash
git clone https://github.com/omertahaoztop/kernmd.git
cd kernmd
mkdir -p /srv/vault
sudo chown -R 10001:10001 /srv/vault
export KERNMD_VAULT_DIR=/srv/vault
export KERNMD_READ_TOKEN="$(openssl rand -hex 24)"
export KERNMD_WRITE_TOKEN="$(openssl rand -hex 24)"
docker compose up -d
```

Üretilen token'ları güvenli yerde saklamasını söyle. Docker Compose konteyneri sunucu kipinde `7474` portunu açar.

---

## Adım 2: Kasayı başlatma ve isteğe bağlı gömüler

Dış durum dizinini oluşturup ilk dizinlemeyi çalıştır (`--demo` geçilmedikçe `<vault>` içine dosya yazmaz):

```bash
# Mevcut veya boş kasa:
kernmd init /kasa/yolu

# Demo kasa (hedef dizin boş olmalı):
kernmd init /kasa/yolu --demo
```

`kernmd init` durum dizini yolunu (`~/.local/share/kernmd/<vault-hash>/config.yaml`) ekrana basar.

- **Kullanıcı yalnız `FTS5` seçtiyse:** Bu adımı atla.
- **Kullanıcı `Ollama` seçtiyse:** `<state-dir>/config.yaml` dosyasını (kasa dışındadır) düzenle:
  ```yaml
  embedding:
    provider: ollama
    base_url: http://127.0.0.1:11434
    model: bge-m3
    is_local: true
  ```
  Ardından `kernmd reindex --embeddings --vault /kasa/yolu` komutunu çalıştır.
- **Kullanıcı `OpenAI uyumlu / OpenRouter` seçtiyse:** Anahtarı YAML içine yazmadan `<state-dir>/config.yaml` dosyasını düzenle:
  ```yaml
  embedding:
    provider: openai
    base_url: https://openrouter.ai/api/v1
    model: google/gemini-embedding-001
    dimensions: 3072
    is_local: false
  ```
  `kernmd reindex --embeddings --vault /kasa/yolu` öncesi çalışma ortamına `KERNMD_EMBED_API_KEY` ver. `visibility: private` etiketli notlar ve hassas klasörler (`kasa`, `sifre`, `secrets`, `credentials`, `private`, `finans`, `vault-secrets`) otomatik atlanır.

---

## Adım 3: Servisi başlatma

### Yerel masaüstü kipi

```bash
kernmd serve --local --vault /kasa/yolu
```

`http://127.0.0.1:7474` adresinden Web UI, REST API ve `/mcp` akış ucunu açar.

### Sunucu kipi

Güçlü token'lar (`KERNMD_READ_TOKEN`, `KERNMD_WRITE_TOKEN`) üretip başlat:

```bash
export KERNMD_VAULT_PATH=/srv/vault
export KERNMD_STATE_DIR=/var/lib/kernmd
export KERNMD_READ_TOKEN="okuma-tokeni"
export KERNMD_WRITE_TOKEN="yazma-tokeni"
kernmd serve --listen :7474
```

Linux üzerinde systemd için `kernmd` sistem kullanıcısını ve `/srv/vault` ile `/var/lib/kernmd` klasörlerini oluştur. Ardından [`deploy/systemd/kernmd.service`](../deploy/systemd/kernmd.service) birimini kur, [`deploy/systemd/config.yaml.example`](../deploy/systemd/config.yaml.example) dosyasını `/etc/kernmd/config.yaml` yoluna, [`deploy/systemd/kernmd.env.example`](../deploy/systemd/kernmd.env.example) dosyasını da `/etc/kernmd/kernmd.env` (`chmod 0640`, grup `kernmd`) yoluna kopyala.

---

## Adım 4: Yapay zeka istemcilerini bağlama (ön izleme, onay, uygulama)

Kullanıcının seçtiği her istemci (`agy`, `omp`, `claude`, `codex`) için şu sırayı izle:

1. Önce salt okunur planı al (**dosya değiştirmez**):
   ```bash
   kernmd clients install <istemci> --vault /kasa/yolu
   ```
2. Hedef yapılandırma yollarını, `.bak` yedek planını, `km-ingest`, `km-lint`, `km-privacy` skill'lerini ve `~/.local/share/kernmd/registry.json` kaydını kullanıcıya göster.
3. Açık onaydan sonra uygula ve doğrula:
   ```bash
   kernmd clients install <istemci> --vault /kasa/yolu --apply
   kernmd clients status <istemci> --vault /kasa/yolu
   ```

Yönetilen istemci kayıtlarını kaldırmak için:

```bash
kernmd clients uninstall <istemci> --vault /kasa/yolu --apply
```

---

## Adım 5: Bitirmeden önce doğrula

İlgili tüm kontrolleri çalıştırıp gerçek çıktıları raporla:

```bash
kernmd --version
kernmd doctor --vault /kasa/yolu --json
```

`kernmd serve` çalışıyorsa sağlık ucunu kontrol et:

```bash
curl -sf http://127.0.0.1:7474/api/v1/health
```

`/kasa/yolu` bir Git deposuysa (ve `--demo` kullanılmadıysa) kasa içine hiç motor dosyası eklenmediğini doğrula:

```bash
git -C /kasa/yolu status --short
```
