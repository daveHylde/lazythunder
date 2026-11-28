# Calendar goes through the add-on, not cache.sqlite or our own CalDAV

Calendar reads, writes, Invite Responses and change notifications go through a WebExtension Experiment in the add-on. The Experiment wraps Thunderbird's internal calendar API (`cal.manager`, `cal.itip`) and is exposed as hub ops and events, just like mail. Thunderbird already owns CalDAV sync, Google OAuth, credentials, alarms and iTIP. Duplicating any of that in Go would drift from what Thunderbird shows.

## Considered Options

- **Read `calendar-data/cache.sqlite` directly, write through the add-on.** Rejected. The cache is an internal format that can be stale or partial, and having two paths makes read-after-write inconsistent.
- **A Go CalDAV client.** Rejected. It would need its own Google OAuth and credential handling, and it would compete with Thunderbird's sync.

## Consequences

- Calendar features require Thunderbird to be running, which is already true for mail.
- The Experiment uses internal Thunderbird APIs that are not stable. Thunderbird upgrades can break it, so it needs tests against the supported Thunderbird versions.
- Reminders stay with Thunderbird. lazythunder does not show alarms.
