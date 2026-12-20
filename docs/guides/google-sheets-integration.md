# Google Workspace connections

Cuan connects to Google's hosted Sheets and Drive MCP servers and stores each
OAuth refresh credential encrypted with its connected service. Sign-in is per
Cuan Owner; the Google account's existing sharing permissions still determine
which spreadsheets and files can be read or changed.

## Configure Cuan once

The Cuan server needs a Google OAuth web client before an Owner can connect:

1. Create or choose a Google Cloud project and enable the APIs for services
   Cuan will use: Google Sheets API and Sheets MCP API, Google Drive API and
   Drive MCP API, and Tasks MCP API. The Google Tasks API is not required.
2. Create a web OAuth client and enable **Use this client for an AI-powered
   agent** in Google Auth Platform.
3. Add the exact callback URL for this Cuan installation as an authorized
   redirect URI:
   `/api/v1/integrations/google-workspace/oauth/callback` on the Cuan origin.
4. Configure these values in the Cuan server's protected runtime environment:
   `CUAN_GOOGLE_WORKSPACE_CLIENT_ID`, `CUAN_GOOGLE_WORKSPACE_CLIENT_SECRET`,
   and `CUAN_GOOGLE_WORKSPACE_REDIRECT_URL` (the complete HTTPS callback URL).
5. Restart Cuan through its managed release process. The Apps & Skills page
   reports whether sign-in is configured.

Google currently lists Sheets MCP as a Developer Preview service. Google may
change its availability or behavior while it remains in preview. Drive MCP is
generally available.

## Connect and use

Open **Settings → Apps & Skills**, then connect Google Sheets, Google Drive, or
Google Tasks and complete Google's consent screen. Cuan requests offline access
and only the scopes needed for the selected service:

- Google Sheets: `drive.readonly`, `drive.file`, `spreadsheets.readonly`, and
  `spreadsheets`.
- Google Drive: `drive.readonly` and `drive.file`.
- Google Tasks: `tasks.readonly` and `tasks`.

Enable that service's skill for Cuan after sign-in.

Google evaluates account and organization policies on every tool call. Cuan
uses Google's `/mcp/v1self` fallback because its chat and task tool runtime
cannot yet display and resume Google's interactive form approvals. The fallback
exposes only calls that work without form elicitation under Google's default
policy. Some calls to shared or external resources may still ask Google for
approval and stop without running. Cuan reports those calls as failed instead
of treating an approval request as a successful write. No approval state is
cached or replayed.

Google Tasks lets Cuan list and read task lists, create and update tasks, move
them between lists, and mark them complete. Delete operations are excluded by
the `/mcp/v1self` endpoint.

Disconnect each service in Apps & Skills to remove its saved connector and
revoke its refresh token. If access expires or is revoked at Google, disconnect
and reconnect from the same page.

## References

- [Configure the Google Sheets MCP server](https://developers.google.com/workspace/sheets/api/guides/configure-mcp-server)
- [Google Sheets MCP tool reference](https://developers.google.com/workspace/sheets/api/reference/mcp)
- [Configure the Google Drive MCP server](https://developers.google.com/workspace/drive/api/guides/configure-mcp-server)
- [Google Drive MCP tool reference](https://developers.google.com/workspace/drive/api/reference/mcp)
- [Google Workspace MCP form approvals](https://developers.google.com/workspace/guides/mcp-elicitation)
