# lazythunder

A lazygit-style terminal UI over a running Thunderbird. It covers mail and calendar.

## Navigation

**Section**:
A top-level area of the UI with its own panes and keys. There are two: Mail and Calendar.
_Avoid_: mode (means modal state, such as input or confirm), tab (means account tab), view

**Account tab**:
A filter on the Mail section that shows one account's mail, or "All inboxes".
_Avoid_: section

**Pane**:
A focusable region inside a Section.

## Writing

**Writing style**:
How the agent writes emails sent from one identity: its Tone and Length bias. Stored in lazythunder's `identities.json`, keyed by the identity's email; friendly and medium when unset.
_Avoid_: profile, persona

**Tone**:
The register of an email: formal, neutral, casual or friendly. Each tone's greeting, closing and manner are a section of the reply guide.
_Avoid_: voice, mood

**Length bias**:
The length (short, medium or long) an identity's replies lean towards from the length of the email they answer.
_Avoid_: target length

**Length template**:
The Parts a short, medium or long email uses, and how large each one is.
_Avoid_: layout

**Part**:
One piece of an email's structure: greeting, intro, body, outro or signoff. Greeting, body and signoff are always present.
_Avoid_: section (a top-level UI area), block

## Calendar

**Calendar**:
A named collection of Events that Thunderbird knows about, such as a CalDAV calendar. A Calendar is either writable or read-only.
_Avoid_: feed, account

**Event**:
A scheduled item (VEVENT) in one Calendar. It is either a one-off Event or a Series.
_Avoid_: appointment, meeting

**Series**:
A recurring Event, defined by its recurrence rule and exceptions.
_Avoid_: recurring event (when you mean the whole), master

**Occurrence**:
One dated instance of a Series. Editing an Occurrence changes only that instance. Editing the Series changes every instance.
_Avoid_: instance, recurrence

**Agenda**:
A chronological list, grouped by day, of the Events and Occurrences from every visible Calendar.
_Avoid_: timeline, schedule

**Visible calendar**:
A Calendar whose Events appear in the Agenda. Visibility is Thunderbird's own per-calendar "show" setting.
_Avoid_: enabled, selected

**Default calendar**:
The Calendar that new Events go into unless you pick another.

## Scheduling

**Invite**:
A message carrying an iTIP request (text/calendar) that asks you to attend an Event.
_Avoid_: invitation email, meeting request

**Response**:
Your answer to an Invite: accept, tentative or decline. It may include a comment, and it can be recorded without sending a reply.
_Avoid_: RSVP, reply (a reply is the message that carries a Response)

**Organizer**:
The identity that owns an Event and sends Invites, updates and cancellations to its Attendees.

**Attendee**:
A person invited to an Event, with a participation status.
_Avoid_: participant, guest
