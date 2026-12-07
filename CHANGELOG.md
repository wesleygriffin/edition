# Changelog

All notable user-facing changes to Edition are documented here. **Settings -> Releases** renders these release notes directly from this file, including offline.

## 2026-12-06: OpenAI support and ignore rules

### Added
- **Ignore articles and keywords:** Choose Ignore on an article to hide it or filter a phrase in one feed or all feeds. Manage rules in Settings under Reading. Saved articles and previously published editions stay intact.

### Changed
- **OpenAI in this fork:** Set `OPENAI_API_KEY` to enable embeddings, story grouping, topics, previous coverage, and briefings. Feed reading still works without a key.

### Fixed
- **OpenAI briefings:** Include the required JSON request in the input so OpenAI accepts story summaries, topic discovery, and Front Page generation.

## 2026-12-05: Release notes, Dark mode, and Passkey sign-in

### Added
- **Release notes in Settings:** Read Edition's changelog directly inside **Settings -> Releases**, bundled into the app so it works offline too.
- **Dark mode and Match-device mode:** Added a WCAG AA+ editorial dark palette, smoked Liquid Glass mobile chrome, zero-flash pre-paint boot, dynamic `<meta name="theme-color">` updates, and a **Theme** selector (`Match device`, `Light`, `Dark`) under **Settings -> Appearance**.

### Changed
- **Public site refresh:** Updated the Edition marketing site templates, bundled Inter typography, and refreshed live product captures.

### Fixed
- **Passkey sign-in on signed-out visits:** `GET /api/auth/status`, `/api/auth/logout`, and `/api/auth/logout-all` now report enrolled passkeys while signed out so **Sign in with Passkey** appears immediately on the login screen.

## 2026-12-01: First-run onboarding, Passkeys, Device Codes, and Tailscale HTTPS

### Added
- **First-run account onboarding:** Authentication is enabled by default (`EDITION_AUTH_DISABLED=true` opts out locally). New installs lock protected routes until an owner creates a username and password in the web UI, with persistent SQLite session signing secrets and `edition reset-password` CLI recovery.
- **WebAuthn passkeys:** Enroll Face ID, Touch ID, or password-manager passkeys right after any non-passkey login, sign in with one tap over HTTPS, and manage passkeys, passwords, or **Sign out everywhere** under **Settings -> Account**.
- **RFC 8628 device-code auth for API clients:** CLI tools and scripts can request a short code via `POST /api/auth/device/start`, send you to `/device?code=...` for browser approval, and receive a revocable Bearer API token without pasting passwords.
- **Per-IP rate limiting and privilege separation:** Added sliding-window rate limits on login, passkey, and device-code routes, and restricted account, token, and passkey management to browser sessions (`403` for Bearer tokens).
- **Tailscale HTTPS serving:** Added `EDITION_PUBLIC_URL` support so Edition runs cleanly behind `tailscale serve --https=443` with Secure Context WebAuthn origins and `Secure` session cookies.

### Changed
- **Offline cache hygiene:** Bumped the Service Worker API cache to `v3`, excluded `/api/settings/` and `/device` navigations from caching, and made logout unconditionally clear IndexedDB, Cache Storage, and in-flight syncs even when offline.

## 2026-11-30: Read-It-Later Queue, API Tokens, and Non-Destructive Unsubscribe

### Added
- **Read-It-Later capture queue:** Save any web URL directly into Edition from the inline **Save URL** bar, Quick Switcher, Apple Shortcuts, PWA Share Target, browser bookmarklet, or `POST /api/saved`, with full Readability HTML extraction, personal notes, refetch, and an unread-first **Saved** view.
- **Personal API tokens:** Create, copy once, and revoke `ed_...` Bearer tokens under **Settings -> Capture** alongside ready-to-copy iOS Shortcut and bookmarklet snippets.

### Changed
- **Instant non-destructive unsubscribe:** Unsubscribing soft-marks a feed (`unsubscribed_at`) instead of deleting historical posts, keeps old saved and read stories intact, excludes unsubscribed feeds from future Front Page editions, and shows clear confirmation loading states.

## 2026-11-29: Pure-Go SQLite Migration, Front Page Editions, and iPhone Duo Polish

### Added
- **Front Page dated editions:** Replaced the horizontal topic bar with a dated Front Page briefing summarizing each topic cluster, paired with on-demand **Previous Coverage** timelines showing related earlier stories.
- **Editable AI prompts:** View, customize, and reset story overview, Front Page edition, and topic clustering prompts under **Settings -> Prompts**.
- **Mobile Liquid Glass and iPhone Duo cover-screen UX:** Added a beveled right/left cover-screen gutter dock, 44px touch targets, swipe-to-save and swipe-to-read trays, scroll auto-mark-read, compact 3-story density, and **Settings -> Reading** controls (including desktop/tablet compact view and configurable collapsed sources).
- **Automatic infinite scroll and full-stream Mark all as read:** Streams load the next page automatically as you scroll, and **Mark all as read** lets you clear either visible items or the entire feed/topic.

### Changed
- **Pure-Go SQLite single-container architecture:** Migrated Edition off PostgreSQL 17 and `pgvector` to a single pure-Go SQLite (`modernc.org/sqlite`, `CGO_ENABLED=0`) container with WAL mode, FTS5 search, an in-memory int8 vector index with float32 rerank, and a `cmd/pg2sqlite` migration tool.
- **Topic streams default to Unread:** Opening a topic cluster now defaults to unread stories instead of showing all stories.

## 2026-11-28: Custom Prompt Topics, Offline-First PWA, and Mobile Redesign

### Added
- **Custom prompt-driven topic clusters:** Define your own topics with a name and natural-language prompt, and preview matching stories before saving.
- **Local-first offline PWA:** Added incremental `/api/sync` delta syncing, an IndexedDB local corpus and query engine, a background Web Worker sync coordinator, offline mutation queueing, and installable PWA icons and manifest.
- **iPhone Duo Safari and mobile/iPadOS layout:** Added safe-area support, hinge-aware two-pane fold/unfold behavior, native swipe action trays, and a condensed two-pane category workspace for **Manage Feeds** with URL editing and OPML import/export.
- **Project documentation and media:** Added MIT license, README, screenshots, and a 1080p promotional video.

### Changed
- **Story-first editorial reading:** Unified visual design with Newsreader and Inter typography, story-first cluster overviews, flush expandable sub-articles with readable text by default, preview thumbnails, keyboard navigation (`j`/`k`, arrows, `?`, `Cmd/Ctrl+K`), and desaturated styling for read stories.

## 2026-11-27: Initial Edition Architecture

### Added
- **Design and core architecture:** Specified Edition as a single-user editorial feed reader combining RSS/Atom ingestion, FreshRSS archive import, LunaRoute embeddings and decision models, automatic story clustering, topic ranking with per-story/per-topic thumbs-up and dimming feedback, and keyboard-first reading.
