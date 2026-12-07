# Edition

This fork keeps the full reader and uses OpenAI for all AI features. Work on the `openai` branch. To incorporate changes from [upstream Edition](https://github.com/obra/edition), fetch `upstream` and merge `upstream/main` into `openai`.

If migrating an existing database, back it up, remove old model overrides, and use `embed-backfill` to populate vectors for the new model. Backfill can incur API charges. Existing briefings remain in the archive. Match scores are model estimates, so review clustering quality before adjusting thresholds.

Edition is a fast, self-hosted, single-user RSS and Atom feed reader built to make heavy subscription lists calm and scannable. It turns overlapping coverage of the same event into one neutral, cited briefing, builds a dated Front Page across your topics, lets you tune what rises or stays quiet while keeping chronological history intact, and includes built-in Read It Later and full offline PWA sync.

Built as a single static Go binary with an embedded React and TypeScript web app, backed by pure-Go SQLite in WAL mode, FTS5 full-text search, and an in-process vector index.

[Tour Edition](https://obra.github.io/edition/) · [Set up Edition and read your first feed](docs/setup.md) · [Install with an agent](llms.txt)

![Edition Front Page dated briefing](docs/media/edition-front-page.png)

> **Promo video:** [`docs/media/edition-promo.mp4`](docs/media/edition-promo.mp4) (script in [`docs/promo/script.md`](docs/promo/script.md); regenerate with `scripts/build-promo-video.py`). It tours story briefings, topics, feed management, and mobile, and does not feature the Front Page or Read It Later.

## What Edition does

- **Dated Front Page editions:** Periodic morning, afternoon, and evening editions summarize what happened across your feeds, followed by sourced briefs for each active topic with inline links and a picker for past editions.
- **Multi-source story briefings with Previous Coverage:** Overlapping posts covering the same event collapse into one story card with a concise neutral summary, inline source links, a floated lead image, nested 3-line source briefs underneath, and an expandable **Previous coverage** panel that searches your archive semantically for earlier reporting on the same topic, company, or product.
- **Auto-discovered and custom prompt-driven topics:** Edition discovers recurring themes across your feeds automatically and lets you create custom topic streams with a **name** and a **clustering prompt**, including live **Preview matches** against recent posts before saving. All summarization and clustering prompts are editable in Settings.
- **Ranked streams with intact chronology:** Mark posts, stories, or topics **More** (`+`) or **Less** (`-`). Downvoted stories collapse to a quiet one-line muted strip without being marked read, and every stream switches between Ranked and Chronological order anytime.
- **Built-in Read It Later:** Paste any public article URL into **Saved** with an optional note, or capture links via the browser bookmarklet, iOS Share Sheet Shortcut, or API. Saved items stay isolated from your RSS firehose and **Mark all as read**, with **Unread** and **All** views and no AI key required.
- **Readability extraction:** Short or truncated RSS items and saved links are extracted into clean readable HTML so opening any source defaults to full-text prose (with one click back to raw feed HTML or the original publisher).
- **Offline-first PWA and fast keyboard navigation:** Desktop gives you Google Reader keyboard speed (`j`/`k` smart paging, `n`/`p` story jumping, `→`/`←` inline source expansion, `g t` quick switcher, `/` search). A background Web Worker syncs your Front Page, streams, hydrated articles, and saved queue into IndexedDB for instant offline reading on phones, tablets, and iPhone Duo, with configurable swipe gestures and no push notifications.
- **Category-organized feed management and FreshRSS migration:** Two-pane feed directory with drag-and-drop recategorization, inline name/URL/category editing, an **Issues** view for failing feeds, non-destructive unsubscribe, OPML 2.0 import and export, and full FreshRSS SQLite history import.
- **Passkeys, password onboarding, and device login:** First-run browser onboarding protects your instance by default, offers WebAuthn passkeys over HTTPS or `localhost`, and supports RFC 8628 device-code login (`/device`) plus hashed Bearer tokens for CLI tools and Shortcuts.

## Screenshots

<table>
  <tr>
    <td colspan="2">
      <img src="docs/media/edition-desktop.png" alt="Multi-source story briefing with inline source citations" />
      <br />
      <sub>Multi-source story briefing combining five overlapping reports into one cited summary.</sub>
    </td>
  </tr>
  <tr>
    <td width="68%">
      <img src="docs/media/edition-custom-topics.png" alt="Manage topics dialog with custom prompt and live preview matches" />
      <br />
      <sub>Define custom topic streams in plain English and preview matching posts before saving.</sub>
    </td>
    <td width="32%">
      <img src="docs/media/edition-mobile.png" alt="Edition mobile Front Page view" />
      <br />
      <sub>Mobile Front Page PWA with bottom tab navigation and offline sync.</sub>
    </td>
  </tr>
  <tr>
    <td colspan="2">
      <img src="docs/media/edition-manage-feeds.png" alt="Category-organized Manage Feeds directory" />
      <br />
      <sub>Two-pane category directory with drag-and-drop organization, inline URL editing, and broken-feed triage.</sub>
    </td>
  </tr>
</table>

## Ignore rules

Choose **Ignore** on an article or an individual source in a story. Hide just that article, or select a phrase and limit it to a feed if desired. **Settings → Reading → Ignored keywords and articles** lets you add and remove rules. Changes apply to existing and future posts across devices after sync.

Phrases match literal substrings in titles and URLs, ignoring ASCII capitalization. An all-feed phrase also hides automatic topics whose names match. Saved articles are exempt. When a story contains a hidden source, its remaining articles appear individually. Removing a rule restores matching articles with their read state intact. New matches stay in the database and skip normal AI processing while hidden.

Published editions remain historical snapshots. Refresh the Front Page to generate a new briefing with the current rules.

## Architecture

Edition runs a SQLite-backed job queue inside the server process. A serialized single writer and concurrent readers share one WAL-mode database file. Incoming articles flow through readability extraction, embedding, event clustering, neutral briefing generation, topic classification, dated Front Page synthesis, and affinity ranking:

```mermaid
flowchart LR
  Feeds["RSS / Atom / JSON Feeds"] --> Poller["Feed Poller"]
  Poller --> Hydrator["Readability Hydrator"]
  Hydrator --> Embedder["Embedder, text-embedding-3-small"]
  Embedder --> Story["Story Clusterer, link + vector + model"]
  Story --> Overview["Neutral Briefing LLM, gpt-6-luna"]
  Embedder --> Topics["Topic Classifier, auto + custom prompts"]
  Story --> Editions["Dated Front Page Editions"]
  Topics --> Editions
  Story --> Ranker["Affinity Ranker & Soft Dimming"]
  Topics --> Ranker
  Ranker --> API["Go HTTP API & Embedded React PWA"]
  Editions --> API
```

- **Storage:** Pure-Go SQLite (`modernc.org/sqlite`, `CGO_ENABLED=0`) in WAL mode with a serialized single writer and concurrent readers. FTS5 full-text search covers article search, and an in-process int8-quantized vector index with exact float32 reranking covers embedding similarity and archive Previous Coverage. Everything lives in one file, `edition.db`, with no external database server. Back up by stopping Edition and copying that file.
- **AI pipeline:** OpenAI embeds articles and scores story and topic matches. The Responses API also writes briefings and editions. Set `OPENAI_API_KEY` to enable these jobs. Article content goes to OpenAI and API usage is billable. Responses requests set `store: false`. Each model is configurable below.

## Quick start (Docker Compose)

[Follow the setup tutorial](docs/setup.md) to start a local reader, check `/api/health`, create your account, and subscribe to your first feed. The stock Compose file listens on every host interface (`0.0.0.0`) with first-run account onboarding enabled by default; the tutorial binds it to `127.0.0.1` before first launch and keeps your database in the `edition_data` volume.

An agent can follow [`llms.txt`](llms.txt) on your behalf. Feed reading and Read It Later work without an OpenAI key. Add one for Front Page editions, generated story briefings, topic discovery, and Previous Coverage.

## Configuration

See [`.env.example`](.env.example) for the complete list. Key environment variables:

| Variable | Default | Purpose |
| --- | --- | --- |
| `EDITION_DB_PATH` | `edition.db` | SQLite database file (`/data/edition.db` under Docker Compose) |
| `EDITION_ADDR` | `:8080` | HTTP listen address inside the container |
| `EDITION_PORT` | `8080` | Host port exposed by `compose.yaml` |
| `EDITION_AUTH_DISABLED` | `false` | Disable login explicitly (local development or tests only) |
| `EDITION_PUBLIC_URL` | *(empty)* | Canonical external HTTPS origin for WebAuthn passkeys and device login URIs |
| `EDITION_RP_ID` / `EDITION_RP_ORIGINS` | *(derived from `EDITION_PUBLIC_URL`)* | Optional WebAuthn Relying Party overrides |
| `EDITION_PASSWORD` / `EDITION_PASSWORD_HASH` | *(empty)* | Optional env-only password override (skipped when using first-run DB onboarding) |
| `EDITION_SESSION_SECRET` | *(auto-generated and stored in SQLite)* | Secret for signing session cookies |
| `EDITION_API_TOKEN` | *(empty)* | Optional static Bearer API token (in addition to tokens created in Settings) |
| `OPENAI_BASE_URL` | `https://api.openai.com/v1` | AI gateway base URL |
| `OPENAI_API_KEY` | *(empty)* | API key (AI jobs pause cleanly when unset) |
| `EDITION_EMBED_MODEL` | `text-embedding-3-small` | Embedding model for vectors |
| `EDITION_DECIDER_MODEL` | `gpt-6-luna` | Responses model supporting strict JSON schemas |
| `EDITION_LLM_MODEL` | `gpt-6-luna` | Full LLM for briefings, editions, and topic naming |
| `EDITION_ALLOW_PRIVATE_FEEDS` | `false` | Allow feed fetches that resolve to private or loopback IP addresses (local testing only) |
| `EDITION_POLLER_WORKERS` | `8` | Concurrent feed poll workers |
| `EDITION_CLUSTER_WINDOW_DAYS` | `30` | Lookback window in days for automatic topic discovery |
| `EDITION_STORY_SIM_THRESHOLD` | `0.72` | Cosine similarity floor for story cluster candidates |
| `EDITION_STORY_DECIDE_THRESHOLD` | `0.70` | Decision probability floor to merge into a story cluster |
| `EDITION_TOPIC_DECIDE_THRESHOLD` | `0.65` | Decision probability floor for topic assignment |
| `EDITION_DIM_THRESHOLD` | `-0.35` | Affinity score threshold below which items soft-dim |
| `EDITION_EMBED_BACKFILL` | `true` | Embed historical articles missing an embedding in the background |
| `EDITION_TIMEZONE` | `UTC` | IANA timezone for edition titles and daypart labels |

## CLI commands

From a fresh checkout, run `npm --prefix web ci` and `make build`. For example:

```bash
./edition serve
./edition import-freshrss --db /path/to/freshrss.sqlite --cluster-days 30
./edition recluster --days 30
./edition cluster-eval --out ./eval-report --days 7 --embed text-embedding-3-small --deciders gpt-6-luna
./edition embed-backfill --batch-size 64
./edition reset-password
```

- **`import-freshrss`**: Imports categories, feeds, articles, read state, and starred favorites from a FreshRSS SQLite database, then enqueues embedding and clustering jobs for recent entries.
- **`recluster`**: Re-runs story clustering and/or topic discovery across the specified lookback window.
- **`cluster-eval`**: Benchmarks embedding and decision model combinations against your real imported feeds and writes an HTML comparison report.
- **`embed-backfill`**: Embeds historical articles that are missing an embedding for the configured model, newest first.
- **`reset-password`**: Resets a database user's password locally and invalidates existing sessions.

### Migrating from PostgreSQL

An existing PostgreSQL Edition database can be copied into SQLite with `pg2sqlite`. The Postgres connection is read-only:

```bash
go run ./cmd/pg2sqlite --pg 'postgres://edition:edition@127.0.0.1:55432/edition?sslmode=disable' --sqlite edition.db
```

The migrator preserves primary keys, rebuilds FTS and vector statistics, verifies row counts and ID ranges, and removes the target on failure. Pass `--overwrite` to replace an existing non-empty target.

## Keyboard shortcuts

| Key | Action |
| --- | --- |
| `j` / `k` | Smart-page through tall cards, then advance or step back |
| `n` / `p` (`Shift+J` / `Shift+K`) | Jump story to story (marks skipped story read) |
| `→` / `←` | Open focused source or essay inline / collapse and step back |
| `o` / `Enter` | Toggle focused item or fold a cluster's sources list |
| `m` | Toggle read / unread |
| `s` | Save or unsave an article. Unsaving a manually captured page removes its local copy. |
| `+` / `-` | Mark "More like this" or softly dim ("Less like this") |
| `v` | Open original article in a new tab |
| `r` | Toggle Ranked / Chronological order |
| `Shift+A` | Mark all read in All Unread, a feed, or a topic |
| `g h` / `g a` / `g s` | Jump to Front Page / All Unread / Saved |
| `g t` | Open quick topic and feed switcher |
| `/` | Focus search |
| `?` | Show keyboard shortcuts |
| `Esc` | Cancel edit or close modal |

## Development

Requires Go 1.26+ and Node.js 22+ only. No external database server is needed; backend tests create temporary SQLite files and clean up after themselves.

```bash
# Run backend tests against self-contained temporary SQLite files
go test -race -count=1 ./...

# Run frontend unit tests, typecheck, and production bundle
npm --prefix web test -- --run
npm --prefix web run typecheck
npm --prefix web run build

# Build standalone binary with embedded SPA
make build
```

### Marketing site

GitHub Actions rebuilds [the public site](https://obra.github.io/edition/) from `main` and deploys only `site/dist/` to GitHub Pages. To preview it on your own computer, run `make site` from the repository root, then:

```bash
python3 -m http.server 8417 --bind 127.0.0.1 --directory site/dist
```

Open `http://127.0.0.1:8417/`. The site builds `/setup/` from [`docs/setup.md`](docs/setup.md) and copies [`llms.txt`](llms.txt) to the site root. It does not replace the reader or require a running Edition instance.

## License

MIT. The marketing site's [asset credits](site/static/CREDITS.md) list the licenses for the self-hosted typefaces and product captures.
