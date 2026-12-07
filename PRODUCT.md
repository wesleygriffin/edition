# Edition

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

Edition is for one reader who subscribes to dozens or hundreds of RSS and Atom feeds and wants to stay caught up without drowning in duplicate posts. Readers host Edition themselves via Docker Compose or hand `llms.txt` to an agent to set up a local instance.

## Product purpose

Turn noisy, overlapping RSS and Atom subscriptions into a calm daily Front Page and a fast, keyboard-driven reading stream you control. Overlapping reports on the same event collapse into one concise, cited briefing with links to every original source.

## Capabilities and constraints

- **Dated Front Page editions:** Periodic morning, afternoon, and evening editions summarize what happened across your feeds alongside well-sourced per-topic briefs and past-edition browsing.
- **Multi-source story briefings and Previous Coverage:** Related posts collapse into one neutral summary with inline citations, nested 3-line source briefs, inline full-text readability extraction, and an expandable Previous Coverage timeline drawn semantically from your archive.
- **Topics and custom prompts:** Edition auto-discovers high-level topics, supports custom plain-English topic streams with live match previews, and exposes summarization and clustering prompts for editing in Settings.
- **Tunable ranking with intact chronology:** Mark posts, stories, or topics More or Less. Downvoted items collapse to a quiet one-line muted strip without being marked read, and every stream toggles between Ranked and Chronological order anytime.
- **Built-in Read It Later:** Save public web URLs with optional notes from the web UI, a desktop bookmarklet, an iOS Share Sheet Shortcut, or Bearer token APIs, kept separate from the RSS firehose.
- **Offline-first PWA:** Background Web Worker delta sync into IndexedDB makes desktop, tablet, mobile, and iPhone Duo reading fast and available offline, with configurable swipe gestures and no push notifications.
- **Self-hosted Go + SQLite:** Single static binary and single SQLite file (`edition.db`) with FreshRSS and OPML 2.0 import, first-run account onboarding, WebAuthn passkeys, and RFC 8628 device-code login for CLI tools.
- **Optional AI:** RSS reading and Read It Later need no API key. Generated Front Pages, briefings, topics, and Previous Coverage use a configured OpenAI key.
- **Explicitly not shipped:** Twitter/X and Threads link imports are not built and must not be promised.

## Evidence on hand

All seven screenshots in `docs/media/` (`edition-front-page.png`, `edition-desktop.png`, `edition-reader-open.png`, `edition-custom-topics.png`, `edition-manage-feeds.png`, `edition-saved.png`, `edition-mobile.png`) are real 2x retina captures from an isolated Edition instance running on curated public RSS feeds via `edition-capture-screenshots`. Verify setup instructions against `compose.yaml`, `.env.example`, `internal/config/config.go`, `internal/api/router.go`, and `/api/health`.
