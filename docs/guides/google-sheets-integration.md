# Google Sheets connection

Cuan connects to Google's hosted Sheets MCP server and stores the OAuth refresh
credential encrypted with the connected service. Sign-in is per Cuan Owner; the
Google account's existing sharing permissions still determine which spreadsheets
can be read or changed.

## Configure Cuan once

The Cuan server needs a Google OAuth web client before an Owner can connect:

1. Create or choose a Google Cloud project and enable Google Sheets API and
   Sheets MCP API.
2. Create a web OAuth client and enable **Use this client for an AI-powered
   agent** in Google Auth Platform.
3. Add the exact callback URL for this Cuan installation as an authorized
   redirect URI:
   `/api/v1/integrations/google-sheets/oauth/callback` on the Cuan origin.
4. Configure these values in the Cuan server's protected runtime environment:
   `CUAN_GOOGLE_SHEETS_CLIENT_ID`, `CUAN_GOOGLE_SHEETS_CLIENT_SECRET`, and
   `CUAN_GOOGLE_SHEETS_REDIRECT_URL` (the complete HTTPS callback URL).
5. Restart Cuan through its managed release process. The Apps & Skills page
   reports whether sign-in is configured.

Google currently lists Sheets MCP as a Developer Preview service. Google may
change availability or behavior while it remains in preview.

## Connect and use

Open **Settings → Apps & Skills → Google Sheets → Connect** and complete Google's
consent screen. Cuan requests offline access and the four scopes Google lists
for the Sheets MCP service: `drive.readonly`, `drive.file`,
`spreadsheets.readonly`, and `spreadsheets`. Then enable the Google Sheets skill
for Cuan.

Google evaluates account and organization policies on every tool call. Cuan
currently uses Google's `/mcp/v1self` fallback because its chat and task tool
runtime cannot yet display and resume Google's interactive form approvals.
Reads and private actions can work; some calls to shared or external resources
may still ask Google for approval and stop without running. Cuan reports those
calls as failed instead of treating an approval request as a successful write.
No approval state is cached or replayed.

Disconnect Google Sheets in Apps & Skills to remove the saved connector and
revoke its refresh token. If access expires or is revoked at Google, disconnect
and reconnect from the same page.

## References

- [Configure the Google Sheets MCP server](https://developers.google.com/workspace/sheets/api/guides/configure-mcp-server)
- [Google Sheets MCP tool reference](https://developers.google.com/workspace/sheets/api/reference/mcp)
- [Google Workspace MCP form approvals](https://developers.google.com/workspace/guides/mcp-elicitation)
