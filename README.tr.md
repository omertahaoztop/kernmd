# kernmd

[English](README.md) · **Türkçe**

Saf Go (`CGO_ENABLED=0`) ile yazılmış tek binary Markdown bilgi motoru. Düz Markdown ve Git klasörlerini tek doğruluk kaynağı kabul eder, kasa dışındaki bir SQLite FTS5 veritabanında dizinler. Gömülü React Web UI, REST API ve MCP sunucusu (`stdio` ile `/mcp` HTTP akışı) tek süreçten çalışır.

`Go 1.27+` | `CGO_ENABLED=0` | `Kasa Kilidi Yok` | `MIT Lisansı`

[![M8ven Score](https://m8ven.ai/badge/mcp/omertahaoztop-kernmd-2xmmsu?v=ec48e841521adcea905fb2c15cce96ab)](https://m8ven.ai/mcp/omertahaoztop-kernmd-2xmmsu?s=readme)

![kernmd bölünmüş Markdown düzenleyici, Mermaid ön izleme ve Denetçi paneli](docs/screenshots/editor-light.png)

## LLM için tek prompt ile kurulum

Şu promptu Claude Code, Codex, Antigravity (`agy`), OMP veya Cursor içine yapıştır. Ajan makineni inceler, kurulum ve iş akışı tercihlerini sorar, `kernmd`'yi kurup doğrulama testini çalıştırır:

```text
https://raw.githubusercontent.com/omertahaoztop/kernmd/main/docs/llm-install.tr.md
adresini oku ve adımları sırasıyla izleyerek bana kernmd kur.
Herhangi bir kurulum veya yapılandırma komutu çalıştırmadan önce bana sor:
1. Kurulum yöntemi (hazır sürüm binary'si, kaynaktan derleme veya Docker Compose)
2. Çalışma kipi (yerel masaüstü veya token korumalı sunucu)
3. Kasa yolu (mevcut Markdown/Obsidian klasörü, yeni boş kasa veya demo kasa)
4. Arama kipi (yalnız FTS5, yerel Ollama veya OpenAI uyumlu / OpenRouter gömüleri)
5. İsteğe bağlı yapay zeka istemci bağlantısı (claude, codex, agy, omp) (--apply öncesi her zaman ön izleme çıktısını göster).
Kurulumu kapatmadan önce iş akışı entegrasyonunu da sor (hook'lar, AGENTS.md/CLAUDE.md kayıt ve arama kuralları, gizlilik sınırları ve isteğe bağlı Git başlatma/otomatik eşitleme).
```

Tam ajan kılavuzu ve doğrulama adımları [`docs/llm-install.tr.md`](docs/llm-install.tr.md) içinde duruyor.

## Görsel tur

| Koyu tema ve `Cmd/Ctrl+K` hibrit arama | Etkileşimli bilgi grafı |
|---|---|
| ![Koyu temada komut paleti hibrit arama ekranı](docs/screenshots/search-dark.png) | ![Etkileşimli bilgi grafı görünümü](docs/screenshots/graph-light.png) |
| **Markdown `tasks/` Kanban panosu** | **`raw/` gelen kutusu ve URL kırpıcı** |
| ![Markdown dosyalarına dayalı görev Kanban panosu](docs/screenshots/tasks-kanban.png) | ![Salt eklemeli ham gelen kutusu ve kaynak takibi](docs/screenshots/inbox-raw.png) |

| Kasa sağlığı ve bakım panosu |
|---|
| ![Kasa bakımı ve sağlık metrikleri panosu](docs/screenshots/triage-health.png) |

## Öne çıkan özellikler

- **Kasaya dokunmaz:** Mevcut Obsidian kasalarını veya düz Markdown klasörlerini olduğu yerde dizinler. SQLite veritabanı (`index.sqlite`), yapılandırma ve hook kayıtları kasanın dışında kalır.
- **Salt yazma `ingest` kapsamı ve temiz AI özeti:** İsteğe bağlı `ingest_token` (`KERNMD_INGEST_TOKEN`), mobil kısayollar için okuma, MCP veya oturum açma yetkisi vermeden yalnızca `POST /api/v1/inbox` (`application/json`, `text/plain` veya multipart) kabul eder. `kernmd export --bundle` ve `GET /api/v1/export/bundle` uçları özel, güvenilmeyen/`raw/`, eski (`superseded`), emekli ve sır içeren notları dışarıda bırakarak tek bir Markdown özeti üretir.
- **Proje bağlama, otomatik sıralama ve denetim:** `kernmd link`, kod depolarını ve git worktree'lerini depoya dosya yazmadan kasadaki projelere bağlayıp `SessionStart` bağlamını kapsar. `inferred` / `medium` / `low` güven düzeyindeki notlar sıralamada zamanla kendiliğinden geriler ve `auto_supersede` ile emekli edilebilir; `doctor` ile Triage ekranı bağlantısız mükerrer notları ve durum çelişkilerini (vektör + kelime tabanlı) raporlar.
- **Türkçe ve teknik metne uygun hibrit arama:** FTS5 içinde `İ/I/ı/i` ile Türkçe noktalama işaretlerini katlarken `192.0.2.10`, `dc1-fw1` veya `--dry-run` gibi teknik terimleri sözdizimi hatasına düşmeden bulur. İsteğe bağlı olarak Ollama veya OpenAI uyumlu vektör gömüleriyle RRF sıralamasında birleşir.
- **Gizlilik ve eskime süzgeci:** `visibility: private` işaretli notlar ile `kasa`, `sifre`, `secrets`, `credentials`, `private`, `finans`, `vault-secrets` klasörleri dış embedding API'lerine gönderilmez ve salt okunur istemcilerden gizlenir. Aktif `supersedes` bağlantısı olan eski notlar aramalardan varsayılan olarak elenir.
- **Tahribatsız frontmatter ve SHA-256 yazımı:** Kanban sürüklemeleri ve üstveri güncellemeleri yalnızca ilgili satırı değiştirip bilinmeyen YAML anahtarlarını, yorumları ve etiket biçimini korur. Eşzamanlı yazmalar `ExpectedChecksum` ve `If-Match` ile korunur.
- **Yerleşik yakalama ve güvenlik:** `tasks/` Kanban panosu ve sıralanabilir liste görünümü, SSRF korumalı URL kırpıcılı `raw/` gelen kutusu, `nosniff`/`sandbox` dosya sunumu, `sources:` derleme durumu ve özel Git referansı (`refs/kernmd/checkpoints/`) altında anlık nokta yönetimi sunar.
- **Çoklu istemci desteği:** `kernmd clients install <agy|omp|claude|codex>` komutu varsayılan olarak ön izleme çıktısı verir (`--apply` ile yazar). Sembolik bağ çakışmalarını engeller, mevcut ayarların `.bak` yedeğini alır, `km-ingest`, `km-lint` ve `km-privacy` skill'lerini kurar, hook destekli istemcilerde (`claude`, `agy`) yalnızca üstveri tutan `Stop` kayıtlarını bağlar.

## Hızlı başlangıç

### Yerel masaüstü (`127.0.0.1:7474`)

Yalnızca loopback arabirimine bağlanır. Origin/CSRF koruması açık gelir, Bearer token gerektirmez:

```bash
kernmd init /kasa/yolu --demo   # Mevcut kasayı yerinde dizinlemek için --demo yazma
kernmd serve --local --vault /kasa/yolu
```

Tarayıcıda `http://127.0.0.1:7474` adresini aç. Yerel MCP istemcilerini `http://127.0.0.1:7474/mcp` ucuna bağlayabilir veya doğrudan `kernmd mcp --vault /kasa/yolu` ile stdio üzerinden çalıştırabilirsin.

### Sunucu kurulumu (token korumalı HTTP ve MCP)

`/api/v1/*` ve `/mcp` uçları için yetki kapsamı ayrılmış Bearer token'lar (`read_token`, `write_token`) ister:

```bash
export KERNMD_VAULT_PATH=/srv/vault
export KERNMD_STATE_DIR=/var/lib/kernmd
export KERNMD_READ_TOKEN="okuma-tokeni"
export KERNMD_WRITE_TOKEN="yazma-tokeni"

kernmd sync
kernmd serve --listen :7474
```

- `read` kapsamı `private` notları ve yolları sansürleyerek `km_search`, `km_read`, `km_context`, `km_list`, `km_recent`, `km_triage` ve `km_task_list` araçlarını açar.
- `readwrite` kapsamı bunlara ek olarak `km_write`, `km_edit`, `km_delete`, `km_task_upsert`, `km_inbox_add`, `km_checkpoint` ve `audience="private"` yetkisi verir. `km_read`, `raw/` altındaki veya `trust: untrusted` etiketli notların başına `untrusted_notice` uyarısı ekler.

## Kurulum

### Hazır sürüm binary'leri

GitHub Releases sayfasından statik `CGO_ENABLED=0` arşivlerini (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`) ile `checksums.txt` dosyasını indir. SHA-256 doğrulamasını yaptıktan sonra `kernmd` ikili dosyasını `PATH` içindeki bir dizine bırak.

### Kaynaktan derleme

Go 1.27+ ve Node.js 26+ gerekir:

```bash
make build
```

Komut Vite arayüzünü `internal/web/dist` altına derleyip `bin/kernmd` yoluna statik binary çıkarır (`VERSION=0.1.0 make build` sürüm etiketini içine gömer).

### Docker

Çok aşamalı ve root olmayan imaj (UID/GID `10001`) `/vault` ve `/state` birimlerini bağlayarak `7474` portunu açar:

```bash
mkdir -p /srv/vault
sudo chown -R 10001:10001 /srv/vault
export KERNMD_VAULT_DIR=/srv/vault
export KERNMD_READ_TOKEN="$(openssl rand -hex 24)"
export KERNMD_WRITE_TOKEN="$(openssl rand -hex 24)"
docker compose up -d
```

### systemd

```bash
sudo useradd --system --home /var/lib/kernmd --shell /usr/sbin/nologin kernmd
sudo mkdir -p /srv/vault /var/lib/kernmd /etc/kernmd
sudo chown -R kernmd:kernmd /srv/vault /var/lib/kernmd
sudo install -m 0755 bin/kernmd /usr/local/bin/kernmd
sudo install -m 0644 deploy/systemd/config.yaml.example /etc/kernmd/config.yaml
sudo install -m 0640 -o root -g kernmd deploy/systemd/kernmd.env.example /etc/kernmd/kernmd.env
# /etc/kernmd/kernmd.env içine KERNMD_READ_TOKEN ve KERNMD_WRITE_TOKEN değerlerini yaz
sudo install -m 0644 deploy/systemd/kernmd.service /etc/systemd/system/kernmd.service
sudo systemctl daemon-reload
sudo systemctl enable --now kernmd
```

Birim dosyası `kernmd` kullanıcısıyla `ProtectSystem=strict`, `NoNewPrivileges=true` ve `ReadWritePaths=/var/lib/kernmd /srv/vault` kısıtlarıyla çalışır.

## Ajan istemcileri ve yaşam döngüsü hook'ları

Kasa içine nokta dosya yazmadan `agy`, `omp`, `claude` veya `codex` bağla. Eşlemeler `~/.local/share/kernmd/registry.json` dosyasında tutulur ve MCP kayıtları `--vault` üzerinden `<state-dir>/config.yaml` dosyasını otomatik keşfeder:

| İstemci | MCP ayarı | Skill dizini | Yaşam döngüsü hook'ları | İş akışı kuralları |
|---|---|---|---|---|
| `claude` | `~/.claude/settings.json` | `~/.claude/skills/` | `~/.claude/settings.json` | `~/.claude/CLAUDE.md` |
| `agy` | `~/.gemini/config/mcp_config.json` | `~/.gemini/config/skills/` | `~/.gemini/config/hooks.json` | `~/.gemini/config/AGENTS.md` |
| `omp` | `~/.omp/agent/mcp.json` | `~/.omp/agent/skills/` | Yok (`AGENTS.md` / `~/.omp/agent/extensions/*.ts`) | `~/.omp/agent/AGENTS.md` |
| `codex` | `~/.codex/config.toml` | `~/.agents/skills/` | Yok (`AGENTS.md`) | `~/.codex/AGENTS.md` |

```bash
# Planlanan değişiklikleri gör (varsayılan ön izleme)
kernmd clients install claude --vault /kasa/yolu

# Ayarları, .bak yedeklerini, skill paketlerini (km-ingest, km-lint, km-privacy) ve kasa kaydını uygula
kernmd clients install claude --vault /kasa/yolu --apply

# Durumu denetle (--vault isteğe bağlı) veya temiz kaldır
kernmd clients status claude
kernmd clients uninstall claude --vault /kasa/yolu --apply
```

- **Kapsamlı sessizlik ve projeler arası eşleme:** `kernmd hook`, `--cwd` yanında `--vault` bayrağını da kabul eder. `KERNMD_SKIP=1` ayarlıysa veya ilgisiz proje dizinindeyse sessiz kalır. Başka bir proje dizininden kayıtlı kasa içindeki dosyaya erişildiğinde `pre-tool-use`, `post-tool-use` ve `stop` tetiklenir.
- **`session-start`:** `visibility: private` notlarını dışarıda bırakarak karakter bütçeli kasa özetini `<kernmd_context type="reference_data">` etiketinde enjekte eder.
- **`pre-tool-use` / `post-tool-use`:** Kasa içindeki ham `grep` veya kabuk aramalarını `km_search` kullanımına yönlendirir (oturum başına en fazla 3 kez) ve düzenlenen Markdown dosyalarını gizli değer yazdırmadan tarar.
- **`stop` ve `receipts`:** `<state-dir>/receipts/YYYY-MM.jsonl` dosyasına yalnızca üstveri tutan aktivasyon kayıtları (`timestamp`, `client`, `session_id`, `path`, `sha256`, `visibility`, `trust`, `action`, `reason`) ekler.

## Başvuru

<details>
<summary><strong>CLI komutları</strong></summary>

| Komut | Açıklama |
|---|---|
| `kernmd init <vault> [--demo] [--state-dir PATH] [--json]` | Kasa dışında durum dizini ile otomatik keşfedilen `config.yaml` dosyasını oluşturur (`--demo` örnek notlar açar) ve dizinler. |
| `kernmd serve [--local] [--vault PATH] [--state-dir PATH] [--listen ADDR] [--config PATH] [--git-auto-sync DUR]` | İlk eşitlemeyi, dosya izleyiciyi, isteğe bağlı Git otomatik eşitlemeyi, Web UI, REST API ve `/mcp` uçlarını çalıştırır. |
| `kernmd mcp [--vault PATH] [--state-dir PATH] [--config PATH]` | MCP sunucusunu stdio üzerinden `readwrite` yetkisiyle sunar. |
| `kernmd search <query> [--mode hybrid\|text\|semantic\|title\|permalink] [--lines N] [--json]` | `--kind`, `--status`, `--project`, `--path-prefix`, `--tags`, `--since`, `--audience` süzgeçleriyle arama yapar. |
| `kernmd sync [--vault PATH] [--state-dir PATH] [--json]` | Eklenen, değişen ve silinen Markdown dosyalarını artımlı olarak eşitler. |
| `kernmd reindex [--embeddings] [--vault PATH] [--state-dir PATH] [--json]` | Kasayı yeniden tarar ve istenirse tüm vektör gömülerini baştan üretir. |
| `kernmd doctor [--stale-days N] [--wiki-schema] [--freshness] [--json]` | Kırık bağlantıları, wiki şemasını, gizli bilgileri, `review_at` tarihlerini, bayat sayfaları, taslakları, yetim oranını, işlenmemiş `raw/` dosyalarını, düşük güven notlarını, tazeliği ve gömü boyutlarını denetler. |
| `kernmd graph export --format graphml\|csv [--folder PATH] [--kind K] [--tag T] [--include-orphans]` | Süzülen bilgi grafını GraphML XML veya CSV biçiminde dışa aktarır. |
| `kernmd checkpoint create [--label TEXT] \| list [--json] \| restore <id>` | `refs/kernmd/checkpoints/` altında özel referanslı Git anlık noktalarını yönetir. |
| `kernmd clients install\|uninstall <agy\|omp\|claude\|codex> [--vault PATH] [--apply] [--force] [--json]` | MCP, hook, skill paketi ve kasa kaydı kurulumunu planlar veya uygular. |
| `kernmd clients status [agy\|omp\|claude\|codex] [--vault PATH] [--json]` | İstemci ayarı, skill'ler ve kayıt için `present`, `incomplete` veya `conflict` durumunu bildirir. |
| `kernmd hook <session-start\|pre-tool-use\|post-tool-use\|stop> [--client NAME] [--cwd PATH] [--vault PATH] [--json]` | Kapsamlı yaşam döngüsü hook'larını çalıştırır (stdin üzerinden JSON da okur). |
| `kernmd receipts [--vault PATH] [--state-dir PATH] [--limit N] [--json]` | `<state-dir>/receipts/YYYY-MM.jsonl` dosyasındaki `Stop` kayıtlarını listeler. |
| `kernmd benchmark <questions.json> [--mode hybrid\|text\|semantic] [--top-k 5] [--json]` | precision@K ölçümü yapar ve `forbidden_paths` gizlilik testlerini çalıştırır. |
| `kernmd version` | Gömülü sürüm numarasını yazar. |

</details>

<details>
<summary><strong>REST API uçları</strong></summary>

`/api/v1/` altındaki kimlik doğrulamalı uçlar:
- Notlar ve gezinme: `GET /api/v1/tree`, `GET/PUT/POST/DELETE /api/v1/notes/{path}`, `GET /api/v1/notes-history/{path}`, `GET /api/v1/search`, `POST /api/v1/sync`, `GET /api/v1/events` (SSE).
- Graf ve bakım: `GET /api/v1/graph`, `GET /api/v1/graph/export?format=graphml|csv`, `GET /api/v1/triage`.
- Görevler (`tasks/`): `GET /api/v1/tasks`, `POST /api/v1/tasks`, `PATCH /api/v1/tasks/{path}` (`If-Match` / `expected_checksum`).
- Gelen kutusu (`raw/`) ve anlık noktalar: `GET /api/v1/inbox`, `POST /api/v1/inbox` (`note`/`clip` JSON veya `multipart/form-data`), `GET /api/v1/raw-assets/{name}`, `GET/POST /api/v1/checkpoints`, `POST /api/v1/checkpoints/{id}/restore`.

</details>

<details>
<summary><strong>Yapılandırma (`config.yaml` ve `KERNMD_*` ortam değişkenleri)</strong></summary>

Yapılandırma dosyası arama sırası: açık `--config`, `KERNMD_CONFIG`, otomatik keşfedilen kasa `<state-dir>/config.yaml` dosyası (`--state-dir`, `--vault`, kasa içi çalışma dizini veya tek başlatılmış kasadan), genel `$XDG_CONFIG_HOME/kernmd/config.yaml` (`~/.config/kernmd/config.yaml`), varsayılanlar. Değer önceliği: varsayılanlar, YAML, `KERNMD_*` ortam değişkenleri, CLI bayrakları.

| YAML anahtarı | Ortam değişkeni | Varsayılan | Notlar |
|---|---|---|---|
| *(CLI `--config`)* | `KERNMD_CONFIG` | Otomatik keşif | Açık YAML yapılandırma yolu (kasa keşfini geçersiz kılar) |
| `vault_path` | `KERNMD_VAULT_PATH` | `""` | Markdown kasa klasörü |
| `state_dir` | `KERNMD_STATE_DIR` | `~/.local/share/kernmd/<hash12>` | `vault_path` dışında olmalı |
| `listen_addr` | `KERNMD_LISTEN_ADDR` | `:7474` (yerelde `127.0.0.1:7474`) | HTTP dinleme adresi |
| `local_mode` | `KERNMD_LOCAL_MODE` | `false` | Bearer token'sız loopback kipi |
| `read_token` | `KERNMD_READ_TOKEN` | `""` | `read` kapsamı Bearer token'ı |
| `write_token` | `KERNMD_WRITE_TOKEN` | `""` | `readwrite` kapsamı Bearer token'ı |
| `embedding.provider` | `KERNMD_EMBED_PROVIDER` | `none` | `none`, `openai` veya `ollama` |
| `embedding.base_url` | `KERNMD_EMBED_BASE_URL` | Sağlayıcı varsayılanı | OpenAI uyumlu uç veya Ollama |
| `embedding.api_key` | `KERNMD_EMBED_API_KEY` | `""` | Embedding API anahtarı |
| `embedding.model` | `KERNMD_EMBED_MODEL` | `""` | Embedding model kimliği |
| `embedding.dimensions` | `KERNMD_EMBED_DIMENSIONS` | `0` | İsteğe bağlı vektör boyut denetimi |
| `embedding.is_local` | `KERNMD_EMBED_IS_LOCAL` | URL'den çıkarılır | Yerel modellerde `true` yap |
| `sensitive_dirs` | `KERNMD_SENSITIVE_DIRS` | `kasa,sifre,secrets,credentials,private,finans,vault-secrets` | Zorunlu `visibility: private` |
| `wiki_schema` | `KERNMD_WIKI_SCHEMA` | `false` | `wiki/` altında `id`, `kind`, `title`, `status` zorunluluğu |
| `stale_days` | `KERNMD_STALE_DAYS` | `90` | `doctor` için bayatlık eşiği |
| `git_auto_sync` | `KERNMD_GIT_AUTO_SYNC` | `0` | Periyodik `commit`, `pull --rebase`, `push` |

</details>

<details>
<summary><strong>Depo mimarisi</strong></summary>

- `cmd/kernmd`: CLI yönlendirme, çalışma zamanı bağlantıları, arka plan gömü işçisi, düzenli kapanma.
- `internal/vault`: Atomik SHA-256 yazımı, sembolik bağ sınırı, `.kernignore`, frontmatter ve parça ayrıştırıcı, bağlantı çıkarma.
- `internal/index`: Saf Go SQLite (`modernc.org/sqlite`), FTS5 şeması, Türkçe karakter katlama, artımlı eşitleyici, `fsnotify` izleyici.
- `internal/search`: FTS5 sorgu üreticisi, OpenAI/Ollama embedding istemcisi, kosinüs vektör dizini, RRF hibrit sıralayıcı.
- `internal/graph`: Anlık bağlantı ve takma ad çözümleyici, `supersedes` dışlama, N-adımlı bağlam, yetim tespiti, GraphML/CSV aktarımı.
- `internal/tasks`: Markdown tabanlı `tasks/` Kanban listesi, oluşturma, yalnız durum satırı yaması, gecikme tespiti.
- `internal/inbox`: Salt eklemeli `raw/` listesi, `sources:` kaynak takibi, SSRF korumalı URL kırpıcı, dosya yükleme, `GIT_INDEX_FILE` anlık noktaları.
- `internal/doctor`: Sağlık tanısı, gizli bilgi tarayıcısı, tazelik/taslak/güven triyajı, kıyaslama çalıştırıcısı.
- `internal/hooks`: Harici kasa kaydı, kapsamlı yaşam döngüsü hook'ları, yönlendirme sınırları, aylık JSONL kayıtları.
- `internal/clients`: Ön izlemeli çoklu istemci kurucusu (`agy`, `omp`, `claude`, `codex`), `.bak` yedekleri, ortak skill paketleri.
- `internal/mcpserver`: Yetki kapsamlı MCP `stdio` ve Streamable HTTP sunucusu.
- `internal/api`: REST API, kimlik doğrulama ve CSRF katmanı, SSE olay merkezi, Git otomatik eşitleyici.
- `internal/web` + `web`: Vite ile derlenip gömülen React/TypeScript Web arayüzü.

</details>

## Gizlilik

kernmd telemetri veya analitik toplamadan yerelde çalışır. Kasa dosyaları ile SQLite dizini diskte kalır. Dış ağ istekleri yalnız yapılandırdığın embedding sağlayıcısı etkinse, URL kırpma (`km_inbox_add` veya Web/REST gelen kutusu) kullanıldığında ya da `git_auto_sync` açıldığında yapılır. Ayrıntı için [`PRIVACY.md`](PRIVACY.md) dosyasına bak.

## Lisans

MIT. Ayrıntı için [`LICENSE`](LICENSE) dosyasına bak.
