package server

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

// defaultProjectID names the catch-all project. Rooms bound to it have no
// identity worth surfacing, so they must read as unbound.
const defaultProjectID = "default"

// projectNameMap loads every project name once per request, so list handlers
// can resolve room bindings without an N+1 query per conversation.
func (s *Server) projectNameMap(ctx context.Context) map[string]string {
	names := map[string]string{}
	if s.projectSvc == nil {
		return names
	}
	list, err := s.projectSvc.ListFiltered(ctx, project.ArchivedFilterAll)
	if err != nil {
		return names
	}
	for _, p := range list {
		if p == nil || p.ID == "" || p.ID == defaultProjectID || p.Name == "" {
			continue
		}
		names[p.ID] = p.Name
	}
	return names
}

// boundProjectName resolves a room's project binding to its display name.
// An empty result means the room is not bound to a meaningful project.
func (s *Server) boundProjectName(ctx context.Context, projectID string) string {
	if projectID == "" || projectID == defaultProjectID || s.projectSvc == nil {
		return ""
	}
	if p, err := s.projectSvc.Get(ctx, projectID); err == nil && p != nil && p.Name != "" {
		return p.Name
	}
	return ""
}

// ChatContact represents a contact in the direct messenger hub (agent or customer).
type ChatContact struct {
	ResolutionObservedAt time.Time            `json:"resolution_observed_at"`
	Resolved             bool                 `json:"resolved"`
	ResolvedAt           *time.Time           `json:"resolved_at,omitempty"`
	HasFollowupActivity  bool                 `json:"has_followup_activity,omitempty"`
	OnlySystemNotices    bool                 `json:"only_system_notices,omitempty"`
	ContactID            string               `json:"contact_id,omitempty"`
	ProjectID            string               `json:"project_id,omitempty"`
	ProjectName          string               `json:"project_name,omitempty"`
	AgentID              string               `json:"agent_id,omitempty"`
	AgentName            string               `json:"agent_name,omitempty"`
	ID                   string               `json:"id"`
	Type                 string               `json:"type"` // "agent" or "customer"
	Name                 string               `json:"name"`
	Email                string               `json:"email,omitempty"`
	Avatar               string               `json:"avatar"`
	Status               string               `json:"status"` // "online", "idle", "offline"
	Product              string               `json:"product,omitempty"`
	GuestUUID            string               `json:"guest_uuid,omitempty"`
	ConversationID       string               `json:"conversation_id"`
	ActorType            string               `json:"actor_type,omitempty"`
	ActorHandle          string               `json:"actor_handle,omitempty"`
	CreatedByTaskID      string               `json:"created_by_task_id,omitempty"`
	WorkflowStatus       string               `json:"workflow_status,omitempty"`
	SearchSnippet        string               `json:"search_snippet,omitempty"`
	SearchMessageID      string               `json:"search_message_id,omitempty"`
	RelatedTasks         []ContactRelatedTask `json:"related_tasks,omitempty"`
	UnreadCount          int                  `json:"unread_count"`
	LastMessage          string               `json:"last_message,omitempty"`
	LastMessageAt        time.Time            `json:"last_message_at,omitempty"`
	UpdatedAt            time.Time            `json:"updated_at"`
	HasMessages          bool                 `json:"has_messages"`
	MessageCount         int                  `json:"message_count"`
	IsOnline             bool                 `json:"is_online"`
	CurrentURL           string               `json:"current_url,omitempty"`
	PageTitle            string               `json:"page_title,omitempty"`
	TaskCount            int                  `json:"task_count"`
	ActiveTasks          int                  `json:"active_tasks"`
	ReviewTasks          int                  `json:"review_tasks"`
	QueuedTasks          int                  `json:"queued_tasks"`
	DoneTasks            int                  `json:"done_tasks"`
	FailedTasks          int                  `json:"failed_tasks"`
	CanceledTasks        int                  `json:"canceled_tasks"`
	ActiveSubstage       string               `json:"active_substage"`
}

// ContactRelatedTask is a compact task reference attached to search results.
type ContactRelatedTask struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Status       string `json:"status"`
	SourceRoomID string `json:"source_room_id,omitempty"`
	ProjectID    string `json:"project_id,omitempty"`
}

// ============================================================================
// INTERNAL DIRECT MESSENGER API - CONTACTS
// ============================================================================

// GET /api/v1/chat/contacts
func (s *Server) handleInternalListContacts(w http.ResponseWriter, r *http.Request) {
	s.ensureDefaultAgentRooms(r.Context())

	typeFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))
	searchQuery := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	if searchQuery == "" {
		searchQuery = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("query")))
	}

	preferences := itemPreferences{}
	if s.authSvc != nil {
		if owner, e := s.authSvc.ValidateToken(r.Context(), auth.ExtractToken(r)); e == nil {
			itemPreferencesMu.Lock()
			saved, readError := readItemPreferences(owner.ID)
			itemPreferencesMu.Unlock()
			if readError != nil {
				respondJSONError(w, 503, "Could not load conversation state. Try again.")
				return
			}
			preferences = saved
		}
	}
	countUnread := func(id string, messages []db.ProjectMessage, isAgent bool) int {
		state := preferences["conversation:"+id]
		cutoff, _ := time.Parse(time.RFC3339Nano, state.ReadAt)
		count := 0
		for _, message := range messages {
			if internalInboxReviewInput(message) || isSystemLifecycleNotice(message) || !message.CreatedAt.After(cutoff) {
				continue
			}
			if isAgent {
				if message.AuthorType == "agent" || message.AuthorType == "system" {
					count++
				} else if message.AuthorType == "user" {
					count = 0
				}
			} else {
				if message.AuthorType == "user" {
					count++
				} else if message.AuthorType == "agent" || message.AuthorType == "system" {
					count = 0
				}
			}
		}
		if state.Unread && count == 0 {
			return 1
		}
		return count
	}
	contacts := make([]ChatContact, 0)
	projectNames := s.projectNameMap(r.Context())

	// Single batch load of rooms and recent messages to eliminate N+1 query storms
	var allRooms []db.ProjectRoom
	var allMessages map[string][]db.ProjectMessage
	var recentMessagesErr error
	roomsByTopic := make(map[string]string)
	roomsByTitle := make(map[string]string)
	roomsByID := make(map[string]db.ProjectRoom)
	if s.projectStudioRepo != nil {
		allRooms, _ = s.projectStudioRepo.ListAllRooms(r.Context())
		allMessages, recentMessagesErr = s.projectStudioRepo.ListRecentMessages(r.Context(), 5)
		for i := range allRooms {
			roomsByID[allRooms[i].ID] = allRooms[i]
			if allRooms[i].Topic != "" && roomsByTopic[allRooms[i].Topic] == "" {
				roomsByTopic[allRooms[i].Topic] = allRooms[i].ID
			}
			if allRooms[i].Title != "" && roomsByTitle[allRooms[i].Title] == "" {
				roomsByTitle[allRooms[i].Title] = allRooms[i].ID
			}
		}
	}
	if allMessages == nil {
		allMessages = make(map[string][]db.ProjectMessage)
	}

	// Count active tasks and total tasks per conversation room
	counts, err := s.readTaskCounts(r.Context())
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Could not load conversation task progress. Try again.")
		return
	}
	resolutionObserved := map[string]time.Time{}
	observeResolution := func(id string, messages []db.ProjectMessage) {
		for _, message := range messages {
			if internalInboxReviewInput(message) || isSystemLifecycleNotice(message) {
				continue
			}
			if message.CreatedAt.After(resolutionObserved[id]) {
				resolutionObserved[id] = message.CreatedAt
			}
		}
	}
	getRoomTaskSummary := func(ids ...string) taskCounts {
		for _, id := range ids {
			if c, ok := counts.Rooms[id]; ok {
				return c
			}
		}
		return taskCounts{}
	}
	getRoomTaskCounts := func(ids ...string) (int, int, int, int, int, int, int) {
		c := getRoomTaskSummary(ids...)
		return c.Total, c.Active, c.Queued, c.Done, c.Failed, c.Review, c.Canceled
	}
	latestTaskUpdatedAtByRoom := map[string]time.Time{}

	var activeAgentsByID map[string]*db.Agent
	var cuanAgent *db.Agent
	var dbAgents []db.Agent
	if typeFilter != "customers" && s.agentRepo != nil {
		if loaded, err := s.agentRepo.ListAgents(r.Context(), db.AgentFilter{Status: db.AgentStatusActive}); err == nil {
			dbAgents = loaded
			activeAgentsByID = make(map[string]*db.Agent, len(dbAgents))
			for i := range dbAgents {
				a := &dbAgents[i]
				activeAgentsByID[a.ID] = a
				if a.Enabled && (a.ID == db.AgentIDCuan || a.Name == db.DefaultAgentHandle) {
					cuanAgent = a
				}
			}
		}
	}

	if typeFilter != "customers" && len(dbAgents) > 0 {
		hasCuanAgent := cuanAgent != nil
		for _, a := range dbAgents {
			if !a.Enabled {
				continue
			}
			// Single Agent Facade: when @cuan is active, hide internal legacy agents from contacts list
			if hasCuanAgent && isLegacyInternalAgent(a.ID) && a.ID != db.AgentIDCuan {
				continue
			}
			roomID := ""
			lastMsg := "No conversations yet."
			lastAt := a.UpdatedAt
			unread := 0
			if id, ok := roomsByTopic["agent:"+a.ID]; ok {
				roomID = id
			} else if id, ok := roomsByTitle[a.Name]; ok {
				roomID = id
			}
			if roomID == "" {
				deterministicID := db.GenerateDeterministicUUID("agent", a.ID)
				for _, candidateID := range []string{deterministicID, "contact_" + a.ID, a.ID} {
					if len(allMessages[candidateID]) > 0 {
						roomID = candidateID
						break
					}
				}
			}
			if roomID != "" {
				if msgs := allMessages[roomID]; len(msgs) > 0 {
					observeResolution(roomID, msgs)
					msgs = visibleInboxMessages(msgs)
					if len(msgs) > 0 {
						if p := clientPreviewMessage(msgs); p != nil {
							lastMsg = p.Content
							lastAt = p.CreatedAt
						} else {
							lastMsg = msgs[len(msgs)-1].Content
							lastAt = msgs[len(msgs)-1].CreatedAt
						}
						unread = countUnread(roomID, msgs, true)
					}
				}
			}
			hasRoom := roomID != ""
			if roomID == "" {
				// Deterministic room UUID for registered agent without pre-creating empty rooms
				roomID = db.GenerateDeterministicUUID("agent", a.ID)
			}
			tc, at, qt, dt, ft, rt, ct := getRoomTaskCounts(roomID, "contact_"+a.ID, a.ID)
			summary := getRoomTaskSummary(roomID, "contact_"+a.ID, a.ID)
			if !summary.LatestUpdatedAt.IsZero() {
				latestTaskUpdatedAtByRoom[roomID] = summary.LatestUpdatedAt
			}
			projectID := ""
			if rm, ok := roomsByID[roomID]; ok {
				projectID = rm.ProjectID
			}
			c := ChatContact{
				ID:          "contact_" + a.ID,
				ProjectID:   projectID,
				ProjectName: projectNames[projectID],
				AgentID:     a.ID, AgentName: a.Name,
				Type:           "agent",
				Name:           a.Name,
				Avatar:         a.Avatar,
				Status:         "idle",
				ConversationID: roomID,
				UnreadCount:    unread,
				LastMessage:    attachmentPreview(lastMsg),
				LastMessageAt:  lastAt,
				UpdatedAt:      lastAt,
				HasMessages:    hasRoom,
				MessageCount:   0,
				IsOnline:       true,
				TaskCount:      tc,
				ActiveTasks:    at,
				QueuedTasks:    qt,
				DoneTasks:      dt,
				FailedTasks:    ft,
				CanceledTasks:  ct,
				ReviewTasks:    rt,
				ActiveSubstage: summary.ActiveSubstage,
			}
			if !hasRoom && tc == 0 && len(allRooms) > 0 {
				continue
			}
			contacts = append(contacts, c)
		}
	}

	if typeFilter != "customers" && len(allRooms) > 0 && activeAgentsByID != nil {
		for _, room := range allRooms {
			if !strings.HasPrefix(room.Topic, "agent-topic:") {
				continue
			}
			a := activeAgentsByID[roomAgentID(room.Topic)]
			if a == nil || !a.Enabled {
				a = cuanAgent
				if a == nil || !a.Enabled {
					continue
				}
			}
			last := "No messages yet."
			at := room.UpdatedAt
			unread := 0
			messageCount := 0
			if messages := allMessages[room.ID]; len(messages) > 0 {
				observeResolution(room.ID, messages)
				messages = visibleInboxMessages(messages)
				messageCount = len(messages)
				if len(messages) > 0 {
					if p := clientPreviewMessage(messages); p != nil {
						last = p.Content
						at = p.CreatedAt
					} else {
						last = messages[len(messages)-1].Content
						at = messages[len(messages)-1].CreatedAt
					}
					unread = countUnread(room.ID, messages, true)
				}
			}
			tc, activeCnt, queuedCnt, doneCnt, failedCnt, reviewCnt, canceledCnt := getRoomTaskCounts(room.ID, "topic_"+room.ID, room.Topic)
			// Task-scoped test rooms are usually opened before their first
			// message. Keep them addressable by ID and search from the start.
			if room.ActorType == db.ActorTypeTaskSession && recentMessagesErr == nil && len(allMessages[room.ID]) == 0 &&
				tc == 0 && room.ResolvedAt == nil && searchQuery == "" {
				continue
			}
			summary := getRoomTaskSummary(room.ID, "topic_"+room.ID, room.Topic)
			if !summary.LatestUpdatedAt.IsZero() {
				latestTaskUpdatedAtByRoom[room.ID] = summary.LatestUpdatedAt
			}
			contacts = append(contacts, ChatContact{ID: "topic_" + room.ID, ProjectID: room.ProjectID, ProjectName: projectNames[room.ProjectID], AgentID: a.ID, AgentName: a.Name, Type: "agent", Name: room.Title, Avatar: a.Avatar, Status: "idle", ConversationID: room.ID, ActorType: room.ActorType, ActorHandle: room.ActorHandle, CreatedByTaskID: room.CreatedByTaskID, UnreadCount: unread, LastMessage: attachmentPreview(last), LastMessageAt: at, UpdatedAt: at, HasMessages: messageCount > 0, MessageCount: messageCount, IsOnline: true, TaskCount: tc, ActiveTasks: activeCnt, QueuedTasks: queuedCnt, DoneTasks: doneCnt, FailedTasks: failedCnt, ReviewTasks: reviewCnt, CanceledTasks: canceledCnt, ActiveSubstage: summary.ActiveSubstage})
		}
	}

	// 3. Customer Live Chat Sessions (from Dojo Live Chat visitors)
	if typeFilter != "agents" {
		sessionList := []*LiveChatSession{}
		contactIDs := map[string]string{}
		saved, err := s.crmList(r.Context())
		if err != nil {
			respondJSONError(w, 503, "Could not load customer conversations")
			return
		}
		crmBySession := make(map[string]*CRMContact, len(saved))
		for i := range saved {
			crmBySession[saved[i].SessionUUID] = &saved[i]
			if saved[i].IsManual {
				continue
			}
			contactIDs[saved[i].SessionUUID] = saved[i].ID
			name := saved[i].Name
			if name == "" {
				name = "Visitor #" + saved[i].ID[:6]
			}
			sessionList = append(sessionList, &LiveChatSession{UUID: saved[i].SessionUUID, GuestUUID: saved[i].GuestUUID, Product: saved[i].Product, Name: name, Email: saved[i].Email, Status: "offline", CreatedAt: saved[i].CreatedAt, UpdatedAt: saved[i].UpdatedAt})
		}

		if len(allRooms) > 0 {
			known := map[string]bool{}
			for _, v := range sessionList {
				known[v.UUID] = true
			}
			for _, rm := range allRooms {
				if !known[rm.ID] && rm.ID != defaultScrumMasterRoomID && rm.ID != defaultAntigravityRoomID && !strings.Contains(strings.ToLower(rm.Title), "scrum") && roomAgentID(rm.Topic) == "" && !strings.Contains(rm.Topic, "Interactive Agent Chat") {
					sessionList = append(sessionList, &LiveChatSession{UUID: rm.ID, GuestUUID: rm.ID, Product: rm.Topic, Name: rm.Title, Status: "offline", CreatedAt: rm.CreatedAt, UpdatedAt: rm.UpdatedAt})
				}
			}
		}

		sort.Slice(sessionList, func(i, j int) bool {
			return sessionList[i].UpdatedAt.After(sessionList[j].UpdatedAt)
		})

		for _, sess := range sessionList {
			lastMsg := ""
			lastAt := sess.UpdatedAt
			unread := 0
			hasMessages := false
			msgCount := 0

			if msgs := allMessages[sess.UUID]; len(msgs) > 0 {
				observeResolution(sess.UUID, msgs)
				msgs = visibleInboxMessages(msgs)
				if len(msgs) > 0 {
					msgCount = len(msgs)
					hasMessages = true
					if p := clientPreviewMessage(msgs); p != nil {
						lastMsg = p.Content
						lastAt = p.CreatedAt
					} else {
						lastMsg = msgs[len(msgs)-1].Content
						lastAt = msgs[len(msgs)-1].CreatedAt
					}
					unread = countUnread(sess.UUID, msgs, false)
				}
			}

			globalChatManager.RLock()
			liveSess := globalChatManager.sessions[sess.UUID]
			isOnline := false
			currURL := ""
			pageTitle := ""
			if liveSess != nil {
				currURL = liveSess.CurrentURL
				pageTitle = liveSess.PageTitle
				if liveSess.Status == "active" && time.Since(liveSess.UpdatedAt) <= 5*time.Minute {
					isOnline = true
				}
			}
			globalChatManager.RUnlock()

			tc, at, qt, dt, ft, rt, ct := getRoomTaskCounts(sess.UUID, "cust_"+sess.UUID)
			summary := getRoomTaskSummary(sess.UUID, "cust_"+sess.UUID)
			if !summary.LatestUpdatedAt.IsZero() {
				latestTaskUpdatedAtByRoom[sess.UUID] = summary.LatestUpdatedAt
			}
			if !hasMessages && (tc > 0 || len(allMessages[sess.UUID]) >= 5) {
				hasMessages = true
			}

			// Skip sessions that have no messages/tasks AND are no longer online to prevent clutter.
			if !hasMessages && !isOnline {
				continue
			}

			status := "offline"
			if isOnline {
				status = "online"
			}

			if lastMsg == "" {
				if isOnline {
					if pageTitle != "" {
						lastMsg = "Viewing: " + pageTitle
					} else if currURL != "" {
						lastMsg = "Viewing: " + currURL
					} else {
						lastMsg = "Online on website"
					}
				} else {
					lastMsg = "A new conversation session has started."
				}
			}

			contactEmail := sess.Email
			if contactEmail == "" && liveSess != nil && liveSess.Email != "" {
				contactEmail = liveSess.Email
			}
			if contactEmail == "" {
				if crmC := crmBySession[sess.UUID]; crmC != nil && crmC.Email != "" {
					contactEmail = crmC.Email
				}
			}

			projectID := ""
			if rm, ok := roomsByID[sess.UUID]; ok {
				projectID = rm.ProjectID
			}
			custContact := ChatContact{
				ContactID:      contactIDs[sess.UUID],
				ProjectID:      projectID,
				ProjectName:    projectNames[projectID],
				ID:             "cust_" + sess.UUID,
				Type:           "customer",
				Name:           sess.Name,
				Email:          contactEmail,
				Avatar:         "",
				Status:         status,
				Product:        sess.Product,
				GuestUUID:      sess.GuestUUID,
				ConversationID: sess.UUID,
				UnreadCount:    unread,
				LastMessage:    attachmentPreview(lastMsg),
				LastMessageAt:  lastAt,
				UpdatedAt:      lastAt,
				HasMessages:    hasMessages,
				MessageCount:   msgCount,
				IsOnline:       isOnline,
				CurrentURL:     currURL,
				PageTitle:      pageTitle,
				TaskCount:      tc,
				ActiveTasks:    at,
				QueuedTasks:    qt,
				DoneTasks:      dt,
				FailedTasks:    ft,
				CanceledTasks:  ct,
				ReviewTasks:    rt,
				ActiveSubstage: summary.ActiveSubstage,
			}
			contacts = append(contacts, custContact)
		}
	}

	if cuanAgent != nil && cuanAgent.Enabled {
		for i := range contacts {
			if contacts[i].Type == "agent" {
				if strings.HasPrefix(contacts[i].ID, "contact_") {
					contacts[i].Name = cuanAgent.Name
				}
				contacts[i].AgentID, contacts[i].AgentName, contacts[i].Avatar = cuanAgent.ID, cuanAgent.Name, cuanAgent.Avatar
			}
		}
	}
	// Filter by search query if specified. Title/contact/product matches use the
	// contact fields; message-content matches use a dedicated content search so
	// older messages are found even when they are no longer the room preview.
	matchedMessages := map[string]db.ProjectMessage{}
	if searchQuery != "" && s.projectStudioRepo != nil {
		// Per-room candidates, not a global newest-first cap: a busy room with
		// many newer matches must not starve an older matching room. Storage
		// already excludes internal/transient matches before applying this
		// bound, so hidden messages cannot crowd out a room's visible match;
		// the skip below stays as a defensive second line.
		candidates, searchErr := s.projectStudioRepo.SearchMessagesByContent(r.Context(), searchQuery, 5)
		if searchErr != nil {
			respondJSONError(w, http.StatusServiceUnavailable, "Could not search conversation messages. Try again.")
			return
		}
		for _, m := range candidates {
			if internalInboxReviewInput(m) || isTransientSystemUpdateNotice(m) {
				continue
			}
			if _, ok := matchedMessages[m.RoomID]; !ok {
				matchedMessages[m.RoomID] = m
			}
		}
	}
	if searchQuery != "" {
		filtered := make([]ChatContact, 0)
		for _, c := range contacts {
			roomTitle := roomsByID[c.ConversationID].Title
			_, contentMatch := matchedMessages[c.ConversationID]
			agentName := c.AgentName
			if !strings.HasPrefix(c.ID, "contact_") {
				// Single-agent facade stamps @cuan onto every topic room; omit it
				// from topic search so queries for the agent/project name match
				// only rooms whose title, project, preview, or messages match.
				agentName = ""
			}
			if contentMatch ||
				strings.Contains(strings.ToLower(c.Name+" "+roomTitle+" "+agentName+" "+c.Email+" "+c.ActorHandle), searchQuery) ||
				strings.Contains(strings.ToLower(c.ProjectName), searchQuery) ||
				strings.Contains(strings.ToLower(c.LastMessage), searchQuery) ||
				strings.Contains(strings.ToLower(c.Product), searchQuery) {
				if m, ok := matchedMessages[c.ConversationID]; ok {
					c.SearchSnippet = memorySnippet(m.Content, searchQuery)
					c.SearchMessageID = m.ID
				} else {
					c.SearchSnippet = memorySnippet(c.LastMessage, searchQuery)
				}
				filtered = append(filtered, c)
			}
		}
		contacts = filtered
	}
	// Shared resolution is independent from each operator's read marker.
	for i := range contacts {
		room := roomsByID[contacts[i].ConversationID]
		contacts[i].ResolvedAt = room.ResolvedAt
		observed := resolutionObserved[contacts[i].ConversationID]
		if observed.IsZero() {
			observed = contacts[i].LastMessageAt
		}
		contacts[i].ResolutionObservedAt = observed
		onlySystemNotices := hasOnlySystemLifecycleNotices(allMessages[contacts[i].ConversationID])
		hasNoUnfinishedTasks := contacts[i].ActiveTasks == 0 && contacts[i].QueuedTasks == 0 && contacts[i].ReviewTasks == 0 && contacts[i].FailedTasks == 0 && contacts[i].TaskCount == contacts[i].DoneTasks+contacts[i].CanceledTasks
		contacts[i].OnlySystemNotices = onlySystemNotices && hasNoUnfinishedTasks
		if onlySystemNotices && hasNoUnfinishedTasks {
			contacts[i].Resolved = true
			contacts[i].UnreadCount = 0
		} else {
			contacts[i].Resolved = room.IsResolved(observed) && hasNoUnfinishedTasks
		}
		if !contacts[i].Resolved && hasNoUnfinishedTasks && contacts[i].DoneTasks > 0 {
			contacts[i].HasFollowupActivity = hasPostTaskFollowupActivity(allMessages[contacts[i].ConversationID], latestTaskUpdatedAtByRoom[contacts[i].ConversationID])
		}
		if contacts[i].Resolved {
			contacts[i].UnreadCount = 0
		} else if preferences["conversation:"+contacts[i].ConversationID].Unread && contacts[i].UnreadCount == 0 {
			contacts[i].UnreadCount = 1
		}
	}
	// Global unread across every tab, so the sidebar badge stays stable while the
	// active tab only loads its own page. Computed before the project filter so the
	// badge never shrinks to a single project's unread.
	unreadTotal := 0
	for _, c := range contacts {
		if c.UnreadCount > 0 {
			unreadTotal++
		}
	}
	// Project filter runs after the global unread so only the returned list and the
	// tab counts narrow to the selected project.
	filteredProjectID := ""
	if projectFilter := strings.TrimSpace(r.URL.Query().Get("project_id")); projectFilter != "" {
		resolvedID := projectFilter
		resolvedName := ""
		if s.projectSvc != nil {
			if p, pErr := s.projectSvc.Get(r.Context(), projectFilter); pErr == nil && p != nil {
				resolvedID = p.ID
				resolvedName = p.Name
			} else if allProjects, listErr := s.projectSvc.List(r.Context()); listErr == nil {
				for _, p := range allProjects {
					if strings.EqualFold(p.ID, projectFilter) || strings.EqualFold(p.Name, projectFilter) {
						resolvedID = p.ID
						resolvedName = p.Name
						break
					}
				}
			}
		}
		filteredProjectID = resolvedID
		filtered := make([]ChatContact, 0, len(contacts))
		for _, c := range contacts {
			if strings.EqualFold(c.ProjectID, projectFilter) ||
				strings.EqualFold(c.ProjectID, resolvedID) ||
				(c.ProjectID == "" && (strings.EqualFold(c.Product, projectFilter) || (resolvedName != "" && strings.EqualFold(c.Product, resolvedName)))) {
				filtered = append(filtered, c)
			}
		}
		contacts = filtered
	}
	// Tab classification + filtering (mirrors web conversationWorkflowTab):
	// every unfinished conversation stays in "discussion" (UI: Aktif); finished
	// or resolved rooms live in "done" (UI: Selesai). Legacy tab/status values
	// "working" and "active" normalize to "discussion".
	tabFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("tab")))
	if tabFilter == "" {
		tabFilter = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	}
	if tabFilter == "all" {
		tabFilter = ""
	} else if tabFilter == "working" || tabFilter == "active" {
		tabFilter = "discussion"
	}
	classifyTab := func(c ChatContact) string {
		if c.Resolved {
			return "done"
		}
		totalTasks := c.TaskCount - c.CanceledTasks
		if totalTasks < 0 {
			totalTasks = 0
		}
		hasTasks := totalTasks > 0
		allTasksDone := hasTasks && c.DoneTasks >= totalTasks && totalTasks > 0 && !c.HasFollowupActivity
		isWorking := c.ActiveTasks > 0
		isQueued := !isWorking && !allTasksDone && c.QueuedTasks > 0
		hasReview := c.ReviewTasks > 0
		hasFailed := c.FailedTasks > 0
		isComplete := allTasksDone || (!isWorking && !isQueued && !hasReview && !hasFailed && c.OnlySystemNotices)
		if isComplete {
			return "done"
		}
		return "discussion"
	}

	// hiddenFromInboxTabs mirrors InboxSubPanel's visibility filter so backend
	// tab_counts never advertise empty visitor sessions or unresolved
	// system-notice-only rooms that the Inbox list intentionally hides.
	hiddenFromInboxTabs := func(c ChatContact) bool {
		if c.OnlySystemNotices && !c.Resolved {
			return true
		}
		if c.Type == "customer" && !c.HasMessages && !c.Resolved {
			return true
		}
		return false
	}

	// Counts per workflow tab in a single pass so the UI can badge tabs without
	// issuing one request per tab.
	tabCounts := map[string]int{"discussion": 0, "done": 0, "all": 0}
	for i := range contacts {
		contacts[i].WorkflowStatus = classifyTab(contacts[i])
		if hiddenFromInboxTabs(contacts[i]) {
			continue
		}
		tabCounts[contacts[i].WorkflowStatus]++
		tabCounts["all"]++
	}

	filtered := contacts
	if tabFilter != "" {
		out := make([]ChatContact, 0, len(contacts))
		for _, c := range contacts {
			if classifyTab(c) == tabFilter {
				out = append(out, c)
			}
		}
		filtered = out
	}

	sort.SliceStable(filtered, func(i, j int) bool { return filtered[i].UpdatedAt.After(filtered[j].UpdatedAt) })

	total := len(filtered)

	// Pagination. Default (no limit/all=true) returns everything for backward compat.
	allMode := r.URL.Query().Get("all") == "true"
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
			if limit > 200 {
				limit = 200
			}
		}
	}
	offset := 0
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	if !allMode && limit > 0 {
		if offset > len(filtered) {
			offset = len(filtered)
		}
		end := offset + limit
		if end > len(filtered) {
			end = len(filtered)
		}
		filtered = filtered[offset:end]
	}

	contacts = filtered

	// Search consumers need the tasks behind a hit without a second round trip.
	// Attach them only to the returned page and only for search requests, so the
	// ordinary inbox list payload stays lean.
	if searchQuery != "" {
		for i := range contacts {
			roomID := contacts[i].ConversationID
			seen := map[string]bool{}
			related := []ContactRelatedTask{}
			addRelated := func(id, title, status, projectID string) {
				if id == "" || seen[id] || len(related) >= 10 {
					return
				}
				seen[id] = true
				related = append(related, ContactRelatedTask{ID: id, Title: title, Status: status, SourceRoomID: roomID, ProjectID: projectID})
			}
			if s.taskSvc != nil {
				if items, err := s.taskSvc.ListTasks(r.Context(), task.TaskFilter{SourceRoomID: roomID}); err == nil {
					for _, item := range items {
						if item != nil {
							addRelated(item.ID, item.Title, string(item.Status), item.ProjectID)
						}
					}
				}
			}
			if s.projectStudioRepo != nil {
				if legacy, err := s.projectStudioRepo.ListTasksByRoomID(r.Context(), roomID); err == nil {
					for _, t := range legacy {
						addRelated(t.ID, t.Title, t.Status, t.ProjectID)
					}
				}
			}
			if len(related) > 0 {
				contacts[i].RelatedTasks = related
			}
		}
	}

	// UI consumers need one representation, not a duplicate compatibility alias.
	// Keep the legacy envelope for existing CLI/integration consumers.
	if r.URL.Query().Get("view") == "list" {
		payload := map[string]any{"contacts": contacts, "total": total, "tab_counts": tabCounts, "unread_total": unreadTotal}
		if filteredProjectID != "" {
			payload["filtered_project_id"] = filteredProjectID
		}
		respondJSON(w, http.StatusOK, payload)
		return
	}
	payload := map[string]interface{}{
		"contacts":      contacts,
		"conversations": contacts,
		"total":         len(contacts),
		"tab_counts":    tabCounts,
		"unread_total":  unreadTotal,
	}
	if filteredProjectID != "" {
		payload["filtered_project_id"] = filteredProjectID
	}
	respondJSON(w, http.StatusOK, payload)
}

// hasPostTaskFollowupActivity reports whether a room with completed tasks has
// newer user/customer messages or an unexecuted cuan-approval proposal after
// the latest task update, so follow-up feedback reopens a Done conversation.
func hasPostTaskFollowupActivity(messages []db.ProjectMessage, latestTaskUpdatedAt time.Time) bool {
	if latestTaskUpdatedAt.IsZero() {
		return false
	}
	for _, m := range messages {
		if internalInboxReviewInput(m) || isSystemLifecycleNotice(m) {
			continue
		}
		if !m.CreatedAt.After(latestTaskUpdatedAt) {
			continue
		}
		if m.AuthorType != "agent" && m.AuthorType != "system" {
			return true
		}
		if strings.Contains(m.Content, "```cuan-approval") || strings.Contains(m.Content, "```cuan-prompt") {
			return true
		}
	}
	return false
}
