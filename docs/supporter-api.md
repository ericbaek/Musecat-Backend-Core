# Supporter API Manual

## Overview
This document covers the supporter verification flow:
- `GET /supporter/score` to inspect the current XP ledger and qualification state
- `POST /supporter/request` to create a verification request when the threshold is met

The score endpoint is ledger-based. It reads `user_level_log` and exposes the XP timeline directly instead of aggregating by arcade.

## XP Rules
- Achievement creation: 2 XP, maximum 10 XP per KST day.
- Achievement comments and likes: 1 XP to the actor, shared maximum 5 XP per KST day. Own-post comments and self likes are excluded. Unlike/re-like cannot reward the same target again; deletion does not refund the cap.
- `public` arcade creation or conversion: `5` XP
- Arcade edit bonus: basic/hour/sns/gtk edits grant `2` XP when eligible. Game edits use the rolling seven-day distinct-entry target `0 → 0`, `1 → 2`, `2 → 4`, `3 → 6`, `4 → 8`, and `5+ → 10` XP; each request receives only the incremental difference from that target already awarded in the window.
- Publishing a new photo earns 2 XP per photo, capped at 10 XP per user and arcade over a rolling seven days. Photo campaign targets earn 4 XP per photo with a 20 XP cap. Uploading, rearranging, removing or restoring a previously published photo earns 0 XP.
- `flag`: `5` XP
- `flag_reaction`: `3` XP
- attendance check-in: `2` XP per successful KST-day first check-in

XP is awarded only to authenticated users whose `username` is non-empty. Until
the one-time username setup is complete, XP-producing actions award `0` and do
not create `user_level` or `user_level_log` records. Public-conversion XP
previews likewise report no eligible XP during this period.

Basic/hour/sns/gtk grants use the existing seven-day cooldown per user +
arcade + part. Game edits instead use a rolling seven-day set of distinct
`arcade_game_id` values. The target is `min(10, 2*n)` and each request gets
only the incremental difference from XP already granted in that window. A
second edit to an entry already counted in the window gets `0`; once the entry
falls out of the seven-day window it can count again. Different users, arcades,
and parts have separate windows. Private arcade edits do not award normal edit
XP. Administrative bulk version updates, campaign updates, and historical
backfill keep their existing policies.

## Ledger Entry Shape
`entries[]` is the machine-readable timeline used by the frontend, ordered from latest to oldest.

| Field | Meaning |
| --- | --- |
| `kind` | Exact `user_level_log.kind` value |
| `source` | High-level source bucket such as `arcade`, `flag`, `flag_reaction`, or `attendance` |
| `action` | Specific action name such as `public`, `basic`, `game`, `photo_submission`, or `check_in` |
| `exp` | XP delta for that ledger entry |
| `previous_exp` | XP before the grant |
| `new_exp` | XP after the grant |
| `created` | Ledger timestamp |
| `arcade_id` | Arcade linked to the action, when applicable |
| `arcade_name` | Arcade display name, when resolvable |
| `target_id` | Primary target id, such as a flag id or reaction id |
| `detail` | Extra parsed context, such as attendance day or edit grant key |

Current `xp:arcade-photo:<arcadeId>:<atomId>` grants and legacy
`xp:arcade-photo-submission:<arcadeId>` rows use `source=arcade` and
`action=photo_submission`. The target is the arcade. Current entries include
`detail.atom_id`. Older `xp:arcade-edit:photo` entries retain `action=photo`
and their original grant keys. Use each row's `exp` for the amount, including
historical rates and corrections.

`xp_feedback.previous_percent_to_next_level` and `xp_feedback.new_percent_to_next_level` show the level-progress percentage before and after the XP change.

## Score Response Shape
`GET /supporter/score` returns:

```json
{
  "total_exp": 341,
  "attendance_exp": 2,
  "qualified": true,
  "threshold": 300,
  "can_request": true,
  "closed": false,
  "entries": [
    {
      "id": "log_124",
      "kind": "xp:attendance:service:2026-04-30",
      "source": "attendance",
      "action": "check_in",
      "exp": 2,
      "previous_exp": 10,
      "new_exp": 12,
      "created": "2026-04-30 10:05:00.000Z",
      "detail": {
        "day": "2026-04-30"
      }
    },
    {
      "id": "log_123",
      "kind": "xp:arcade-public:arcade_123",
      "source": "arcade",
      "action": "public",
      "exp": 10,
      "previous_exp": 0,
      "new_exp": 10,
      "created": "2026-04-30 10:00:00.000Z",
      "arcade_id": "arcade_123",
      "arcade_name": "Sample Arcade",
      "target_id": "arcade_123"
    }
  ],
  "latest_request": {
    "id": "req_123",
    "status": "rejected",
    "exp_total": 341,
    "qualified": true,
    "created": "2026-04-30 10:30:00.000Z"
  }
}
```

## Endpoint: GET /supporter/score
Authenticated current-user lookup for supporter verification progress.

### Request
- Method: `GET`
- Path: `/supporter/score`
- Auth: required (`Authorization: Bearer <token>`)

### Success Response
- Status: `200 OK`
- Body: XP response with a ledger timeline

### Error Responses
- `401 Unauthorized` when the token is missing or invalid
- `502 Bad Gateway` if ledger loading fails

## Endpoint: POST /supporter/request
Creates a supporter verification request.

### Request
- Method: `POST`
- Path: `/supporter/request`
- Auth: required (`Authorization: Bearer <token>`)

### Behavior
- The server recomputes the current supporter XP at request time.
- While applications are open, if the user has at least `300` XP, a request record is created with `pending` status.
- After commit, Full queues one best-effort operational notification for the pending request. A duplicate request queues none.
- If the XP is below `300`, the request is rejected.

### Success Response
- Status: `200 OK`
- Body:

```json
{
  "id": "req_123",
  "status": "pending",
  "qualified": true,
  "exp": {
    "total_exp": 341,
    "attendance_exp": 2,
    "qualified": true,
    "threshold": 300,
    "can_request": true,
    "closed": false,
    "entries": []
  }
}
```

### Error Responses
- `400 Bad Request` when the XP threshold is not met
- `401 Unauthorized` when the token is missing or invalid
- `409 Conflict` when an active pending or approved request already exists
- `410 Gone` when founding applications have closed. At 2027-01-01 00:00 KST
  the score returns `closed=true` and `can_request=false`. Seasonal grants
  then use the award ledger. Pausing seasonal issuance does not reopen requests.
- `502 Bad Gateway` for request creation failures

## Frontend Notes
- Render `entries[]` as a timeline from latest to oldest rather than a per-arcade scoreboard.
- Use `source`, `action`, and `kind` as the primary translation keys.
- `exp` remains the immediate XP delta for the action that just occurred.
- The latest request block is optional and may be omitted when the user has never applied.
