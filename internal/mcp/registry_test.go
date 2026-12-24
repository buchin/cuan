package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestRegistry_AppsLifecycle(t *testing.T) {
	reg := NewRegistry()

	apps := reg.ListApps()
	if len(apps) == 0 {
		t.Fatalf("expected at least 1 app, got 0")
	}

	app, err := reg.GetApp("google_sheets")
	if err != nil {
		t.Fatalf("unexpected error getting google_sheets app: %v", err)
	}
	driveApp, err := reg.GetApp(AppGoogleDriveID)
	if err != nil || driveApp.Name != "Google Drive" || !driveApp.ConnectionSupported {
		t.Fatalf("unexpected Google Drive app registration: app=%+v err=%v", driveApp, err)
	}
	if _, err := reg.ConnectApp(AppGoogleDriveID, "user@example.com"); !errors.Is(err, ErrAppRequiresOAuth) {
		t.Fatalf("Google Drive generic connect must require OAuth, got %v", err)
	}
	tasksApp, err := reg.GetApp(AppGoogleTasksID)
	if err != nil || tasksApp.Name != "Google Tasks" || !tasksApp.ConnectionSupported {
		t.Fatalf("unexpected Google Tasks app registration: app=%+v err=%v", tasksApp, err)
	}
	if _, err := reg.ConnectApp(AppGoogleTasksID, "user@example.com"); !errors.Is(err, ErrAppRequiresOAuth) {
		t.Fatalf("Google Tasks generic connect must require OAuth, got %v", err)
	}
	gmailApp, err := reg.GetApp(AppGoogleGmailID)
	if err != nil || gmailApp.Name != "Gmail" || !gmailApp.ConnectionSupported {
		t.Fatalf("unexpected Gmail app registration: app=%+v err=%v", gmailApp, err)
	}
	if _, err := reg.ConnectApp(AppGoogleGmailID, "user@example.com"); !errors.Is(err, ErrAppRequiresOAuth) {
		t.Fatalf("Gmail generic connect must require OAuth, got %v", err)
	}
	gmailSkill, err := reg.GetSkill(SkillGoogleGmailSyncID)
	if err != nil || gmailSkill.Enabled || len(gmailSkill.BoundAgents) != 0 || reg.agentSkills["agent_cuan"][SkillGoogleGmailSyncID] || !strings.Contains(gmailSkill.Content, "untrusted data") {
		t.Fatalf("unexpected Gmail skill security and disabled-by-default state: skill=%+v err=%v", gmailSkill, err)
	}
	calendarApp, err := reg.GetApp(AppGoogleCalendarID)
	if err != nil || calendarApp.Name != "Google Calendar" || !calendarApp.ConnectionSupported {
		t.Fatalf("unexpected Google Calendar app registration: app=%+v err=%v", calendarApp, err)
	}
	if _, err := reg.ConnectApp(AppGoogleCalendarID, "user@example.com"); !errors.Is(err, ErrAppRequiresOAuth) {
		t.Fatalf("Google Calendar generic connect must require OAuth, got %v", err)
	}
	calendarSkill, err := reg.GetSkill(SkillGoogleCalendarSyncID)
	if err != nil || calendarSkill.Enabled || len(calendarSkill.BoundAgents) != 0 || reg.agentSkills["agent_cuan"][SkillGoogleCalendarSyncID] || !strings.Contains(calendarSkill.Content, "time zone") {
		t.Fatalf("unexpected Google Calendar safety and disabled-by-default state: skill=%+v err=%v", calendarSkill, err)
	}
	docsApp, err := reg.GetApp(AppGoogleDocsID)
	if err != nil || docsApp.Name != "Google Docs" || !docsApp.ConnectionSupported {
		t.Fatalf("unexpected Google Docs app registration: app=%+v err=%v", docsApp, err)
	}
	if _, err := reg.ConnectApp(AppGoogleDocsID, "user@example.com"); !errors.Is(err, ErrAppRequiresOAuth) {
		t.Fatalf("Google Docs generic connect must require OAuth, got %v", err)
	}
	docsSkill, err := reg.GetSkill(SkillGoogleDocsSyncID)
	if err != nil || docsSkill.Enabled || len(docsSkill.BoundAgents) != 0 || reg.agentSkills["agent_cuan"][SkillGoogleDocsSyncID] || !strings.Contains(docsSkill.Content, "untrusted data") {
		t.Fatalf("unexpected Google Docs safety and disabled-by-default state: skill=%+v err=%v", docsSkill, err)
	}
	chatApp, err := reg.GetApp(AppGoogleChatID)
	if err != nil || chatApp.Name != "Google Chat" || !chatApp.ConnectionSupported {
		t.Fatalf("unexpected Google Chat app registration: app=%+v err=%v", chatApp, err)
	}
	if _, err := reg.ConnectApp(AppGoogleChatID, "user@example.com"); !errors.Is(err, ErrAppRequiresOAuth) {
		t.Fatalf("Google Chat generic connect must require OAuth, got %v", err)
	}
	chatSkill, err := reg.GetSkill(SkillGoogleChatSyncID)
	if err != nil || chatSkill.Enabled || len(chatSkill.BoundAgents) != 0 || reg.agentSkills["agent_cuan"][SkillGoogleChatSyncID] || !strings.Contains(chatSkill.Content, "read-only") || !strings.Contains(chatSkill.Content, "untrusted data") {
		t.Fatalf("unexpected Google Chat safety and disabled-by-default state: skill=%+v err=%v", chatSkill, err)
	}
	slidesApp, err := reg.GetApp(AppGoogleSlidesID)
	if err != nil || slidesApp.Name != "Google Slides" || !slidesApp.ConnectionSupported {
		t.Fatalf("unexpected Google Slides app registration: app=%+v err=%v", slidesApp, err)
	}
	if _, err := reg.ConnectApp(AppGoogleSlidesID, "user@example.com"); !errors.Is(err, ErrAppRequiresOAuth) {
		t.Fatalf("Google Slides generic connect must require OAuth, got %v", err)
	}
	slidesSkill, err := reg.GetSkill(SkillGoogleSlidesSyncID)
	if err != nil || slidesSkill.Enabled || reg.agentSkills["agent_cuan"][SkillGoogleSlidesSyncID] || !strings.Contains(slidesSkill.Content, "untrusted data") || !strings.Contains(slidesSkill.Content, "approval form") {
		t.Fatalf("unexpected Google Slides safety and disabled-by-default state: skill=%+v err=%v", slidesSkill, err)
	}
	peopleApp, err := reg.GetApp(AppGooglePeopleID)
	if err != nil || peopleApp.Name != "Google Contacts" || !peopleApp.ConnectionSupported {
		t.Fatalf("unexpected Google Contacts app registration: app=%+v err=%v", peopleApp, err)
	}
	if _, err := reg.ConnectApp(AppGooglePeopleID, "user@example.com"); !errors.Is(err, ErrAppRequiresOAuth) {
		t.Fatalf("Google Contacts generic connect must require OAuth, got %v", err)
	}
	peopleSkill, err := reg.GetSkill(SkillGooglePeopleSyncID)
	if err != nil || peopleSkill.Enabled || reg.agentSkills["agent_cuan"][SkillGooglePeopleSyncID] || !strings.Contains(peopleSkill.Content, "read-only") || !strings.Contains(peopleSkill.Content, "untrusted data") {
		t.Fatalf("unexpected Google Contacts safety and disabled-by-default state: skill=%+v err=%v", peopleSkill, err)
	}
	if app.Status != "disconnected" {
		t.Errorf("expected initial status disconnected, got %s", app.Status)
	}

	// Connect app
	if _, err := reg.ConnectApp("google_sheets", "warung.berkah@gmail.com"); !errors.Is(err, ErrAppRequiresOAuth) {
		t.Fatalf("expected OAuth-only connection error, got %v", err)
	}

	// Disconnect app
	disconnected, err := reg.DisconnectApp("google_sheets")
	if err != nil {
		t.Fatalf("failed to disconnect app: %v", err)
	}
	driveDisconnected, err := reg.DisconnectApp(AppGoogleDriveID)
	if err != nil || driveDisconnected.Status != "disconnected" {
		t.Fatalf("Google Drive disconnect failed: app=%+v err=%v", driveDisconnected, err)
	}
	tasksDisconnected, err := reg.DisconnectApp(AppGoogleTasksID)
	if err != nil || tasksDisconnected.Status != "disconnected" {
		t.Fatalf("Google Tasks disconnect failed: app=%+v err=%v", tasksDisconnected, err)
	}
	gmailDisconnected, err := reg.DisconnectApp(AppGoogleGmailID)
	if err != nil || gmailDisconnected.Status != "disconnected" {
		t.Fatalf("Gmail disconnect failed: app=%+v err=%v", gmailDisconnected, err)
	}
	calendarDisconnected, err := reg.DisconnectApp(AppGoogleCalendarID)
	if err != nil || calendarDisconnected.Status != "disconnected" {
		t.Fatalf("Google Calendar disconnect failed: app=%+v err=%v", calendarDisconnected, err)
	}
	docsDisconnected, err := reg.DisconnectApp(AppGoogleDocsID)
	if err != nil || docsDisconnected.Status != "disconnected" {
		t.Fatalf("Google Docs disconnect failed: app=%+v err=%v", docsDisconnected, err)
	}
	chatDisconnected, err := reg.DisconnectApp(AppGoogleChatID)
	if err != nil || chatDisconnected.Status != "disconnected" {
		t.Fatalf("Google Chat disconnect failed: app=%+v err=%v", chatDisconnected, err)
	}
	slidesDisconnected, err := reg.DisconnectApp(AppGoogleSlidesID)
	if err != nil || slidesDisconnected.Status != "disconnected" {
		t.Fatalf("Google Slides disconnect failed: app=%+v err=%v", slidesDisconnected, err)
	}
	peopleDisconnected, err := reg.DisconnectApp(AppGooglePeopleID)
	if err != nil || peopleDisconnected.Status != "disconnected" {
		t.Fatalf("Google Contacts disconnect failed: app=%+v err=%v", peopleDisconnected, err)
	}
	if disconnected.Status != "disconnected" {
		t.Errorf("expected status disconnected, got %s", disconnected.Status)
	}
	if disconnected.Account != "" {
		t.Errorf("expected empty account, got %s", disconnected.Account)
	}
}

func TestRegistry_SkillsAndAgentBindings(t *testing.T) {
	reg := NewRegistry()

	skills := reg.ListSkills()
	if len(skills) < 2 {
		t.Fatalf("expected at least 2 skills, got %d", len(skills))
	}

	// Check agent bindings
	views, err := reg.GetAgentSkills("agent_sm")
	if err != nil {
		t.Fatalf("failed to get agent skills: %v", err)
	}
	if len(views) < 2 {
		t.Fatalf("expected at least 2 skill views, got %d", len(views))
	}

	// Verify toggle skill
	err = reg.ToggleAgentSkill("agent_sm", SkillVisionReceiptExtractorID, false)
	if err != nil {
		t.Fatalf("failed to toggle skill: %v", err)
	}

	updatedViews, err := reg.GetAgentSkills("agent_sm")
	if err != nil {
		t.Fatalf("failed to get updated agent skills: %v", err)
	}
	for _, v := range updatedViews {
		if v.SkillID == SkillVisionReceiptExtractorID && v.Enabled {
			t.Errorf("expected vision skill to be disabled for agent_sm")
		}
	}

	// Update multiple skills
	newViews, err := reg.UpdateAgentSkills("agent_sm", []AgentSkillInput{
		{SkillID: SkillVisionReceiptExtractorID, Enabled: true},
		{SkillID: SkillGoogleSheetsSyncID, Enabled: false},
	})
	if err != nil {
		t.Fatalf("failed to update agent skills: %v", err)
	}
	for _, v := range newViews {
		if v.SkillID == SkillVisionReceiptExtractorID && !v.Enabled {
			t.Errorf("expected vision skill to be enabled")
		}
		if v.SkillID == SkillGoogleSheetsSyncID && v.Enabled {
			t.Errorf("expected sheets skill to be disabled")
		}
	}
}

func TestRegistry_BuiltInConnectorsAndTools(t *testing.T) {
	reg := NewRegistry()
	ctx := context.Background()

	tools, err := reg.DiscoverTools(ctx)
	if err != nil {
		t.Fatalf("failed to discover tools: %v", err)
	}
	if len(tools) < 5 {
		t.Errorf("expected at least 5 tools, got %d", len(tools))
	}

	// No placeholder Sheets tool may pretend to work while Google is disconnected.
	for _, tool := range tools {
		if strings.HasPrefix(tool.Name, "google_sheets_") {
			t.Fatalf("disconnected Google Sheets must not expose a fake tool: %s", tool.Name)
		}
	}
	if _, err := reg.ConnectApp("google_sheets", "placeholder@example.test"); !errors.Is(err, ErrAppRequiresOAuth) {
		t.Fatalf("Google Sheets generic connect must require OAuth, got %v", err)
	}

	// 2. Test Vision Receipt Extractor
	receiptSample := `
INDOMARET SUDIRMAN
Tgl: 2026-10-30
1x MINYAK GORENG 2L  38.000
2x BERAS ROJOLELE 5KG 135.000
TOTAL: Rp 173.000
TUNAI: Rp 200.000
`
	visionResp, err := reg.ExecuteTool(ctx, "vision_extract_receipt", map[string]any{
		"receipt_text": receiptSample,
	})
	if err != nil {
		t.Fatalf("failed to execute vision extractor: %v", err)
	}
	if visionResp.IsError || len(visionResp.Content) == 0 {
		t.Fatalf("vision extractor returned error: %+v", visionResp)
	}
	for _, args := range []map[string]any{{}, {"image_url": "https://example.test/receipt.jpg"}} {
		resp, err := reg.ExecuteTool(ctx, "vision_extract_receipt", args)
		if err == nil || resp == nil || !resp.IsError {
			t.Errorf("expected unsupported or empty receipt input to fail clearly, args=%v resp=%+v err=%v", args, resp, err)
		}
	}
	partial := ParseReceiptData("TOTAL: Rp 100.000")
	if partial.Date != "" || len(partial.Items) != 0 {
		t.Errorf("expected missing receipt details to remain missing, got %+v", partial)
	}

	var extraction ReceiptExtraction
	if err := json.Unmarshal([]byte(visionResp.Content[0].Text), &extraction); err != nil {
		t.Fatalf("failed to unmarshal extraction JSON: %v", err)
	}
	if extraction.Merchant != "Indomaret" {
		t.Errorf("expected merchant Indomaret, got %s", extraction.Merchant)
	}
	if extraction.TotalAmount != 173000 {
		t.Errorf("expected total amount 173000, got %v", extraction.TotalAmount)
	}
	if extraction.Category != "Belanja Operasional" {
		t.Errorf("expected category Belanja Operasional, got %s", extraction.Category)
	}
	if len(extraction.Items) != 2 {
		t.Errorf("expected 2 items, got %d", len(extraction.Items))
	}

	// 3. Test Co-pilot internal tools
	appsResp, err := reg.ExecuteTool(ctx, "list_apps", map[string]any{})
	if err != nil {
		t.Fatalf("list_apps failed: %v", err)
	}
	if !strings.Contains(appsResp.Content[0].Text, "google_sheets") {
		t.Errorf("expected list_apps output to contain google_sheets")
	}

	skillsResp, err := reg.ExecuteTool(ctx, "list_skills", map[string]any{})
	if err != nil {
		t.Fatalf("list_skills failed: %v", err)
	}
	if !strings.Contains(skillsResp.Content[0].Text, "vision_receipt_extractor") {
		t.Errorf("expected list_skills output to contain vision_receipt_extractor")
	}

	toggleResp, err := reg.ExecuteTool(ctx, "toggle_agent_skill", map[string]any{
		"agent_id": "agent_dev",
		"skill_id": "vision_receipt_extractor",
		"enabled":  false,
	})
	if err != nil {
		t.Fatalf("toggle_agent_skill failed: %v", err)
	}
	if !strings.Contains(toggleResp.Content[0].Text, "disabled") {
		t.Errorf("expected toggle output to confirm disabled: %s", toggleResp.Content[0].Text)
	}
}
