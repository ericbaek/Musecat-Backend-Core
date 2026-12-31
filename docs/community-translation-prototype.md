# Community Translation Prototype

Posts, comments and replies publish immediately in their source language. After the five-minute edit window, the worker creates translations for the six other locales among ko-KR, en-US, ja-JP, zh-CN, zh-TW, vi-VN and id-ID.

## Configuration

```dotenv
MUSECAT_COMMUNITY_TRANSLATIONS_ENABLED=false
OPENAI_API_KEY=your-openai-api-key
MUSECAT_TRANSLATION_MODEL=gpt-6-luna
MUSECAT_TRANSLATION_BASE_URL=https://api.openai.com/v1
MUSECAT_TRANSLATION_REASONING_EFFORT=none
MUSECAT_TRANSLATION_GLOSSARY=maimai DX: preserve official spelling
MUSECAT_COMMUNITY_TRANSLATIONS_PUBLIC=false
```

Core includes an OpenAI adapter. Full also supports the masked Hermes pull worker. Requests use strict JSON Schema output,
`store=false`, and `reasoning_effort=none` by default. Set the effort to `low` to
compare quality. `OPENAI_API_KEY` must be set in the backend `.env`; never expose
it in frontend environment variables. Full reads `.env` before `.env.community.local`,
and already-set variables take precedence.

At launch, `MUSECAT_COMMUNITY_TRANSLATIONS_ENABLED=false` disables provider setup
and cron registration even when `OPENAI_API_KEY` is present. Set it to `true`
only for deliberate prototype testing. When it is off or the API key is empty,
Korean posts remain available with `translation_status=pending`. Failures retry at one, five, fifteen,
and sixty-minute intervals, up to five total attempts.

## Smoke test

Create an active-user token, then publish a Korean post:

```sh
curl -X POST http://localhost:8090/community/post \
  -H 'Authorization: Bearer YOUR_TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"title":"기체 상태","body":"CHUNITHM SUN 기체가 2층에 있습니다.","flair":"tip"}'
```

The response is immediately public through:

```sh
curl 'http://localhost:8090/community/posts?locale=ko-KR'
```

For prototype testing, set `MUSECAT_COMMUNITY_TRANSLATIONS_ENABLED=true` and
restart before publishing. After five minutes, confirm that `translation_status`
becomes `ready`. While
`MUSECAT_COMMUNITY_TRANSLATIONS_PUBLIC=false`, an English or Japanese request
still returns Korean with `translated=false`. After reviewing stored results,
keep the runtime enabled, enable publication and restart the service:

```dotenv
MUSECAT_COMMUNITY_TRANSLATIONS_ENABLED=true
MUSECAT_COMMUNITY_TRANSLATIONS_PUBLIC=true
```

```sh
curl 'http://localhost:8090/community/posts?locale=ja-JP'
```

The response then uses the cached Japanese variant with `translated=true`.
No provider call occurs during a read request.

## Phase-one boundaries

- Originals are labeled `ko-KR`; phase one assumes Korean authors and does not
  run a separate language-detection call.
- Posts support an optional game series and flair; missing flair becomes
  `chitchat`.
- Comments, reactions, mentions, and reports are intentionally deferred.
- Core defines the fresh-bootstrap schema. Backend Full must add the equivalent
  schema through its own guarded forward migration before deployment.

## Community images and profile achievements

POST/PUT `/community/post` also accept multipart `body`, `title`, `game_series`, `flair` and repeated `photos` files. Maximum eight files per post, 10 MiB per file; JPEG, PNG, WebP and GIF content is verified server-side. JSON edits preserve existing photos; multipart edits append within the same total limit. Responses contain ordered `photos` filenames. Public PocketBase file delivery provides originals and `600x600`/`1200x0` thumbnails.

GET `/community/posts?author=USER_ID&flair=achievement&has_images=true` selects image-bearing active achievements before pagination/counting. Flairs: achievement, question, tip, news, event, art, chitchat.

## Author edit and delete

The web timeline and detail card expose Edit/Delete only to the signed-in author.
Editing loads the Korean original even when a translated version is being shown.
PUT edits title (if present), body, game series and flair within the original fixed
five-minute window; JSON edits preserve attached photos. Failed edits retain the draft.
DELETE `/community/post?id=...` requires an active authenticated author, has no
five-minute restriction and returns 204, including retries. It sets `status=deleted`,
clears photos and translations and prevents further public reads and worker claims.
Deletion does not physically erase the internal post tombstone or original text.
The web asks for confirmation and refreshes the feed or returns from detail to the feed.

## Canonical launch descriptions and XP

`community_post.body_document` is the required canonical Tiptap JSON source. The
legacy database `body` field is removed only after guarded atomic conversion of
all posts. API `body` remains a derived plain-text response and legacy plain-text
request adapter. Launch accepts paragraphs, text, hard breaks and typed user/arcade
mentions; formatting marks, links, HTML and embedded media are rejected. Translation
remains disabled at launch. Existing mention references are derived and retained
for notification liveness queries.

Achievement creation awards its author 2 XP, capped at 10 XP per KST calendar day.
Comments and likes award the actor 1 XP, sharing a 5 XP daily cap. Own-post comments
and self likes are excluded. Existing level eligibility applies. Rewards and the
source mutation commit together; edits and deletes do not refund caps. Stable like
identities prevent unlike/re-like rewards, including across days.
