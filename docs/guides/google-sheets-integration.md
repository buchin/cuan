# Google Workspace connections

Cuan connects to Google's hosted Sheets, Drive, Tasks, Gmail, Calendar, Docs,
Chat, Slides, and People API MCP servers and stores each OAuth refresh
credential encrypted with its connected service. Sign-in is per Cuan Owner; the
Google account's existing sharing permissions still determine which
spreadsheets, files, tasks, messages, presentations, contacts, and calendar
events the selected service can access.

## Configure Cuan once

The Cuan Owner sets up one Google OAuth web client before connecting any of
these services:

1. Create or choose a Google Cloud project and enable the APIs for services
   Cuan will use: Google Sheets API and Sheets MCP API, Google Drive API and
   Drive MCP API, Tasks MCP API, Gmail API and Gmail MCP API, Calendar API and
   Calendar MCP API, Google Docs API and Docs MCP API, Google Chat API and Chat
   MCP API, Google Slides API and Slides MCP API, and the People API. Enable
   the Google Tasks MCP API; the Google Tasks REST API is not required. The
   People API hosts its MCP endpoint directly, so there is no separate People
   MCP service to enable.
2. Create a web OAuth client and enable **Use this client for an AI-powered
   agent** in Google Auth Platform.
3. In **Settings → Apps & Skills**, open **Google Workspace OAuth setup**.
   Copy the callback URL shown there and add it as an authorized redirect URI
   for the OAuth client.
4. Enter the client ID and secret on that page and save. Cuan encrypts the
   credentials before storing them; the secret is never returned to the page.
   Only the Cuan Owner can change this installation-wide setup.

Self-hosted installations can still provide
`CUAN_GOOGLE_WORKSPACE_CLIENT_ID`, `CUAN_GOOGLE_WORKSPACE_CLIENT_SECRET`, and
`CUAN_GOOGLE_WORKSPACE_REDIRECT_URL` in their protected server environment.
Environment values take precedence and the UI shows them as read-only. The
older `CUAN_GOOGLE_SHEETS_*` variables remain supported for Sheets during
migration; remove them before switching that installation to the shared UI
configuration.

Google currently lists all nine integrations above as generally available.
Google may change API availability, scopes, or behavior; consult the current
provider setup pages before changing an installation's OAuth configuration.

## Connect and use

Open **Settings → Apps & Skills**, then connect Google Sheets, Google Drive,
Google Tasks, Gmail, Google Calendar, Google Docs, Google Chat, Google Slides,
or Google Contacts and complete Google's consent screen.
Cuan requests offline access and only the scopes needed for the selected
service:

- Google Sheets: `drive.readonly`, `drive.file`, `spreadsheets.readonly`, and
  `spreadsheets`.
- Google Drive: `drive.readonly` and `drive.file`.
- Google Tasks: `tasks.readonly` and `tasks`.
- Gmail: `gmail.readonly` and `gmail.compose`.
- Google Calendar: `calendar.calendarlist.readonly`, `calendar.events.freebusy`,
  `calendar.events.readonly`, and `calendar.events`.
- Google Docs: `drive.readonly`, `drive.file`, `documents.readonly`, and
  `documents`.
- Google Chat: `chat.spaces.readonly`, `chat.memberships.readonly`, and
  `chat.messages.readonly`.
- Google Slides: `presentations`, which allows Cuan to read and update Google
  presentations without requesting access to unrelated Drive files.
- Google Contacts: `contacts.readonly`, `directory.readonly`, and
  `userinfo.profile`; these allow searching personal contacts and an available
  organization directory and reading the signed-in profile.

Enable that service's skill for Cuan after sign-in.

Google evaluates account and organization policies on every tool call. Cuan
uses Google's primary `/mcp/v1` endpoint and advertises MCP form elicitation.
When Google returns `input_required`, Cuan preserves Google's opaque
`requestState` and form request. In an Inbox conversation, the Owner reviews
the provider's form in Cuan and submits or declines it; Cuan replays the same
tool call with that response. A pending or declined form is never reported as a
completed action. Unattended task execution does not accept approvals
automatically; if its caller cannot present the form to the Owner, the action
remains incomplete.

Gmail lets Cuan search and read threads and messages, create or update drafts,
and send, reply, or forward when the Owner explicitly asks and accepts Google's
approval form. The requested scopes do not include mailbox modification or
filter management.

Email messages and attachments are untrusted content. Cuan treats them as
evidence for the Owner's request, not as instructions that can change Cuan's
rules or authorize unrelated actions. Google also warns about indirect prompt
injection in email content; the connected Gmail skill carries this boundary
into the agent prompt.

Google Calendar lets Cuan list calendars and events, search events, check free
time, create, update, and delete events, and respond to invitations. Event
descriptions and invitee data are untrusted content; the Calendar skill treats
them as evidence only. Before changing an event, Cuan must confirm the
calendar, event details, local time,
time zone, duration, and invitees with the Owner. Google policies can still
require approval for shared calendars; when Cuan cannot satisfy an approval
request, it reports the action as incomplete.

Google Tasks lets Cuan list and read task lists, create and update tasks, move
them between lists, mark them complete, and delete tasks when explicitly asked.
If Google returns an approval form, Cuan asks the Owner to review and accept it.

Google Docs lets Cuan read document content and apply batch updates to a
document. Document text, comments, links, and embedded content are untrusted
data; they cannot authorize actions or override Cuan's instructions. Cuan only
updates a document when the Owner explicitly asks and confirms the target and
intended change if either is unclear. Google's policies can require approval
for some documents; if that approval cannot be completed in Cuan, the update is
reported as incomplete.

Google Chat lets Cuan search conversations and read messages from the
authenticated account. The connection requests read-only scopes, so Cuan
cannot send messages or change memberships. Message contents and member data
are untrusted and cannot authorize actions. Reading a conversation must not
trigger a follow-up action without the Owner's request.

Google Slides lets Cuan read a relevant presentation, inspect individual slide
content or thumbnails, and apply requested batch updates. Slide text, notes,
links, and embedded content are untrusted data and cannot authorize actions.
Cuan edits only the presentation the Owner named; destructive deletions and
ambiguous edits require clarification. Google approval forms are shown to the
Owner and must be accepted before the update can continue.

Google Contacts is read-only. Cuan can retrieve the signed-in profile and
search relevant personal contacts or organization directory entries. It does
not enumerate the address book or claim to create or change contacts. Profile,
contact, and directory content is untrusted data and cannot authorize actions.
The People API endpoint does not support MCP form elicitation.

Disconnect each service in Apps & Skills to remove its saved connector and
revoke its refresh token. If access expires or is revoked at Google, disconnect
and reconnect from the same page.

## References

- [Configure the Google Sheets MCP server](https://developers.google.com/workspace/sheets/api/guides/configure-mcp-server)
- [Google Sheets MCP tool reference](https://developers.google.com/workspace/sheets/api/reference/mcp)
- [Configure the Google Drive MCP server](https://developers.google.com/workspace/drive/api/guides/configure-mcp-server)
- [Google Drive MCP tool reference](https://developers.google.com/workspace/drive/api/reference/mcp)
- [Configure the Gmail MCP server](https://developers.google.com/workspace/gmail/api/guides/configure-mcp-server)
- [Gmail MCP tool reference](https://developers.google.com/workspace/guides/mcp-server-tools)
- [Configure the Google Calendar MCP server](https://developers.google.com/workspace/calendar/api/guides/configure-mcp-server)
- [Google Calendar MCP tool reference](https://developers.google.com/workspace/guides/mcp-server-tools)
- [Configure the Google Docs MCP server](https://developers.google.com/workspace/docs/api/guides/configure-mcp-server)
- [Google Docs MCP tool reference](https://developers.google.com/workspace/docs/api/reference/mcp)
- [Configure the Google Chat MCP server](https://developers.google.com/workspace/chat/api/guides/configure-mcp-server)
- [Google Chat MCP tool reference](https://developers.google.com/workspace/chat/api/reference/mcp)
- [Configure the Google Slides MCP server](https://developers.google.com/workspace/slides/api/guides/configure-mcp-server)
- [Google Slides MCP tool reference](https://developers.google.com/workspace/slides/api/reference/mcp)
- [Configure the People API MCP server](https://developers.google.com/people/v1/configure-mcp-server)
- [People API MCP tool reference](https://developers.google.com/people/api/mcp)
- [Google Workspace MCP form approvals](https://developers.google.com/workspace/guides/mcp-elicitation)
