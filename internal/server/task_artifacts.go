package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/task"
)

type taskAgentWorkspaceKey struct{}
type preparedTaskArtifact struct {
	attachment conversationAttachment
	data       []byte
}

func readTaskArtifacts(root *os.Root, taskID, attemptID string, paths []string, evidenceRoots ...*os.Root) ([]preparedTaskArtifact, error) {
	var evidenceRoot *os.Root
	if len(evidenceRoots) > 0 {
		evidenceRoot = evidenceRoots[0]
	}
	if (root == nil && evidenceRoot == nil) || len(paths) > 16 {
		return nil, errors.New("File delivery requires the bound task workspace and at most sixteen files")
	}
	var result []preparedTaskArtifact
	seen := map[string]bool{}
	// Workspace and session output roots can contain copies of the same
	// deliverable. Validate every source, but show one identical named file.
	delivered := map[string]bool{}
	total := 0
	for _, sourcePath := range paths {
		path, selectedRoot := sourcePath, root
		if strings.HasPrefix(path, "session:") {
			path = strings.TrimPrefix(path, "session:")
			selectedRoot = evidenceRoot
		}
		if selectedRoot == nil || !filepath.IsLocal(path) || len(path) > 512 || seen[sourcePath] {
			return nil, errors.New("Use unique paths relative to this task's workspace")
		}
		seen[sourcePath] = true
		for _, part := range strings.Split(filepath.ToSlash(path), "/") {
			lower := strings.ToLower(part)
			if strings.HasPrefix(part, ".") || strings.HasPrefix(lower, "id_rsa") || strings.HasPrefix(lower, "id_ed25519") || lower == "credentials.json" {
				return nil, errors.New("Hidden files, credentials and private keys cannot be attached")
			}
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".pem", ".key", ".p12", ".pfx":
			return nil, errors.New("Private key files cannot be attached")
		}
		f, err := selectedRoot.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, fmt.Errorf("Output file %q is unavailable in this task's bound workspace", sourcePath)
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > attachmentLimit {
			f.Close()
			return nil, errors.New("Attach regular output files of at most 10 MB each")
		}
		data, err := io.ReadAll(io.LimitReader(f, attachmentLimit+1))
		f.Close()
		if err != nil || len(data) > attachmentLimit {
			return nil, errors.New("The output file could not be read within the size limit")
		}
		total += len(data)
		if total > 25<<20 {
			return nil, errors.New("Output files exceed the 25 MB total limit")
		}
		hash := sha256.Sum256(data)
		deliveryKey := filepath.Base(path) + ":" + hex.EncodeToString(hash[:])
		if delivered[deliveryKey] {
			continue
		}
		delivered[deliveryKey] = true
		id := delegationMessageID("task-artifact:" + taskID + ":" + attemptID + ":" + sourcePath + ":" + hex.EncodeToString(hash[:]))
		kind := mime.TypeByExtension(filepath.Ext(path))
		if kind == "" {
			switch strings.ToLower(filepath.Ext(path)) {
			case ".md", ".markdown":
				kind = "text/markdown; charset=utf-8"
			case ".txt", ".text", ".log", ".diff", ".patch":
				kind = "text/plain; charset=utf-8"
			case ".json":
				kind = "application/json"
			case ".png":
				kind = "image/png"
			case ".jpg", ".jpeg":
				kind = "image/jpeg"
			case ".webp":
				kind = "image/webp"
			case ".gif":
				kind = "image/gif"
			case ".svg":
				kind = "image/svg+xml"
			case ".ico":
				kind = "image/x-icon"
			case ".bmp":
				kind = "image/bmp"
			case ".html", ".htm":
				kind = "text/html; charset=utf-8"
			case ".csv":
				kind = "text/csv; charset=utf-8"
			case ".tsv":
				kind = "text/tab-separated-values; charset=utf-8"
			default:
				kind = "application/octet-stream"
			}
		}
		a := conversationAttachment{ID: id, Name: filepath.Base(path), Type: kind, Size: int64(len(data)), URL: "/api/v1/chat/attachments/" + id}
		if isImageAttachmentNameOrType(a.Name, a.Type) && !isValidImageAttachmentBytes(a.Name, data) {
			return nil, fmt.Errorf("Output image %q is empty or invalid", sourcePath)
		}
		result = append(result, preparedTaskArtifact{a, data})
	}
	return result, nil
}

func isValidImageAttachmentBytes(name string, data []byte) bool {
	if len(data) == 0 {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif":
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		return err == nil && cfg.Width > 0 && cfg.Height > 0
	case ".webp":
		return len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP"
	case ".svg":
		return bytes.Contains(bytes.ToLower(data), []byte("<svg"))
	default:
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		return err == nil && cfg.Width > 0 && cfg.Height > 0
	}
}

func (s *Server) taskArtifactOwner(ctx context.Context, d *task.TaskDetailResponse) (string, error) {
	if d == nil {
		return "", errors.New("The task's original conversation owner is unavailable")
	}
	if d.SourceRoomID != "" {
		if store, ok := s.projectStudioRepo.(db.InboxRequestRepository); ok {
			if requests, err := store.ListInboxRequests(ctx, d.SourceRoomID); err == nil {
				for _, q := range requests {
					if d.SourceMessageID != "" && matchMessageID(q.MessageID, d.SourceMessageID) && q.OwnerID != "" {
						return q.OwnerID, nil
					}
				}
				if d.SourceMessageID == "" {
					for _, q := range requests {
						if q.OwnerID != "" {
							return q.OwnerID, nil
						}
					}
				}
			} else if d.SourceMessageID != "" {
				return "", errors.New("Conversation ownership is unavailable")
			}
		} else if d.SourceMessageID != "" {
			return "", errors.New("Conversation ownership is unavailable")
		}
	}
	if s.taskSvc != nil {
		if launch, err := s.taskSvc.LatestLaunch(ctx, d.ID); err == nil && launch != nil && launch.OwnerID != "" {
			return launch.OwnerID, nil
		}
	}
	if s.authSvc != nil {
		if ownerID, err := s.authSvc.OwnerID(ctx); err == nil && ownerID != "" {
			return ownerID, nil
		}
	}
	return "", errors.New("The task's original conversation owner is unavailable")
}

var errArtifactDeliveryConflict = errors.New("A different file delivery already exists for this attempt; check it before retrying")

func (s *Server) publishTaskArtifacts(ctx context.Context, d *task.TaskDetailResponse, owner string, files []preparedTaskArtifact) error {
	return s.publishTaskArtifactsWithKey(ctx, d, owner, files, "task-delivery:"+d.LatestAttempt.ID)
}

// taskActivityDeliveryAttachmentIDs recovers files recorded while a task had
// no Inbox room. A task can be linked to a room later, so its output may live
// in the task timeline instead of a project_messages delivery. Match the
// deterministic activity ID for the exact attempt and delivery kind; this
// keeps ordinary deliverables separate from native visual-verifier captures.
func taskActivityDeliveryAttachmentIDs(d *task.TaskDetailResponse, attemptID, deliveryKind string) []string {
	if d == nil || d.ID == "" || attemptID == "" || (deliveryKind != "task-delivery:" && deliveryKind != "task-visual-delivery:") {
		return nil
	}
	wantedID := taskActivityID("task-files", d.ID, deliveryKind+attemptID)
	for _, activity := range d.Activities {
		if activity == nil || activity.ID != wantedID || activity.TaskID != d.ID || activity.AttemptID == nil || *activity.AttemptID != attemptID || activity.ActivityType != "work_files" || activity.Author != "Cuan" {
			continue
		}
		_, ids := decodeAttachmentMessage(activity.Message)
		return ids
	}
	return nil
}

func isPlainTextLogArtifact(name string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	return ext == ".log" || ext == ".txt"
}

// existingRoomArtifactHashes returns a map of (filename, sha256) pairs already
// delivered in prior work-session messages in the same room to their existing
// attachment ID (excluding message currentMsgID so retries for the same attempt
// remain strictly idempotent). Only attachments whose filename matches
// wantedNames are read from disk.
func (s *Server) existingRoomArtifactHashes(ctx context.Context, roomID, owner, currentMsgID string, wantedNames map[string]struct{}) map[string]string {
	if s.projectStudioRepo == nil || roomID == "" || owner == "" || len(wantedNames) == 0 {
		return nil
	}
	messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, roomID)
	if err != nil || len(messages) == 0 {
		return nil
	}
	seen := make(map[string]string)
	for _, msg := range messages {
		if msg.ID == currentMsgID {
			continue
		}
		text, attIDs := decodeAttachmentMessage(msg.Content)
		if text != "Files from this work session" || len(attIDs) == 0 {
			continue
		}
		for _, attID := range attIDs {
			meta, path, err := loadAttachment(owner, attID)
			if err != nil {
				continue
			}
			if _, wanted := wantedNames[meta.Name]; !wanted {
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			sum := sha256.Sum256(data)
			key := meta.Name + "\x00" + hex.EncodeToString(sum[:])
			if _, exists := seen[key]; !exists {
				seen[key] = attID
			}
		}
	}
	return seen
}

// allowsCrossAttemptArtifactFolding reports whether a room delivery may drop
// duplicate (filename, sha256) bytes or coalesce repeated plain-text logs into
// an earlier attempt's message. Native visual captures, verification attempts,
// and live-inspection attempts require an immutable, attempt-complete delivery
// manifest at delegationMessageID(key), so folding is disabled for them.
func (s *Server) allowsCrossAttemptArtifactFolding(ctx context.Context, d *task.TaskDetailResponse, key string) bool {
	if d == nil || d.SourceRoomID == "" || s.projectStudioRepo == nil {
		return false
	}
	if strings.HasPrefix(key, "task-visual-delivery:") {
		return false
	}
	attemptID := ""
	if strings.HasPrefix(key, "task-delivery:") {
		attemptID = strings.TrimPrefix(key, "task-delivery:")
	} else if d.LatestAttempt != nil {
		attemptID = d.LatestAttempt.ID
	}
	if s.taskSvc != nil && attemptID != "" {
		store := s.taskSvc.Store()
		if proof, err := task.VerificationIntentForAttempt(ctx, store, &d.Task, attemptID); err != nil || proof != nil {
			return false
		}
		if live, err := task.LiveInspectionForAttempt(ctx, store, &d.Task, attemptID); err != nil || live != nil {
			return false
		}
	}
	return true
}

func (s *Server) publishTaskArtifactsWithKey(ctx context.Context, d *task.TaskDetailResponse, owner string, files []preparedTaskArtifact, key string) error {
	if len(files) == 0 {
		return nil
	}
	id := delegationMessageID(key)
	foldRoomArtifacts := s.allowsCrossAttemptArtifactFolding(ctx, d, key)
	var reusedIDs []string
	if foldRoomArtifacts {
		wantedNames := make(map[string]struct{}, len(files))
		for _, f := range files {
			wantedNames[f.attachment.Name] = struct{}{}
		}
		existingHashes := s.existingRoomArtifactHashes(ctx, d.SourceRoomID, owner, id, wantedNames)
		if len(existingHashes) > 0 {
			filtered := make([]preparedTaskArtifact, 0, len(files))
			for _, f := range files {
				sum := sha256.Sum256(f.data)
				k := f.attachment.Name + "\x00" + hex.EncodeToString(sum[:])
				if prevID, dup := existingHashes[k]; dup {
					reusedIDs = append(reusedIDs, prevID)
					continue
				}
				filtered = append(filtered, f)
			}
			files = filtered
			if len(files) == 0 {
				// Record the reused attachment IDs in this attempt's work_files
				// activity so inboxReviewImages still sees every artifact the
				// current attempt submitted, without posting a duplicate chat bubble.
				if d.LatestAttempt != nil && s.taskSvc != nil && s.taskSvc.Store() != nil && len(reusedIDs) > 0 {
					attemptID := d.LatestAttempt.ID
					activityID := taskActivityID("task-files", d.ID, key)
					manifest := encodeAttachmentMessage("Files from this work session", reusedIDs)
					if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: activityID, TaskID: d.ID, AttemptID: &attemptID, ActivityType: "work_files", Author: "Cuan", Message: manifest, CreatedAt: time.Now().UTC()}); err != nil {
						log.Printf("[artifacts] task=%s attempt=%s record reused work_files failed: %v", d.ID, attemptID, err)
					}
				}
				return nil
			}
		}
	}
	ids := make([]string, 0, len(files))
	for _, file := range files {
		a := file.attachment
		dir, err := attachmentDirectory(owner, a.ID)
		if err != nil {
			return err
		}
		if err = os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if _, _, err = loadAttachment(owner, a.ID); err != nil {
			if err = os.WriteFile(filepath.Join(dir, "content"+filepath.Ext(a.Name)), file.data, 0600); err != nil {
				return err
			}
			raw, _ := json.Marshal(a)
			if err = os.WriteFile(filepath.Join(dir, "metadata.json"), raw, 0600); err != nil {
				return err
			}
		}
		ids = append(ids, a.ID)
	}
	if len(reusedIDs) > 0 && d.SourceRoomID != "" && d.LatestAttempt != nil && s.taskSvc != nil && s.taskSvc.Store() != nil {
		attemptID := d.LatestAttempt.ID
		activityID := taskActivityID("task-files", d.ID, key)
		combined := append(append([]string{}, reusedIDs...), ids...)
		manifest := encodeAttachmentMessage("Files from this work session", combined)
		if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: activityID, TaskID: d.ID, AttemptID: &attemptID, ActivityType: "work_files", Author: "Cuan", Message: manifest, CreatedAt: time.Now().UTC()}); err != nil {
			log.Printf("[artifacts] task=%s attempt=%s record combined work_files failed: %v", d.ID, attemptID, err)
		}
	}
	content := encodeAttachmentMessage("Files from this work session", ids)
	if d.SourceRoomID == "" {
		attemptID := ""
		if d.LatestAttempt != nil {
			attemptID = d.LatestAttempt.ID
		}
		activityID := taskActivityID("task-files", d.ID, key)
		if activities, err := s.taskSvc.Store().ListActivities(ctx, d.ID); err == nil {
			for _, existing := range activities {
				if existing.ID != activityID {
					continue
				}
				if existing.ActivityType == "work_files" && existing.Author == "Cuan" && existing.Message == content && existing.AttemptID != nil && *existing.AttemptID == attemptID {
					return nil
				}
				return errArtifactDeliveryConflict
			}
		} else {
			return err
		}
		var attempt *string
		if attemptID != "" {
			attempt = &attemptID
		}
		return s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: activityID, TaskID: d.ID, AttemptID: attempt, ActivityType: "work_files", Author: "Cuan", Message: content, CreatedAt: time.Now().UTC()})
	}
	if existing, err := s.projectStudioRepo.GetMessageByID(ctx, id); err == nil && existing != nil {
		if existing.RoomID == d.SourceRoomID && existing.Content == content {
			return nil
		}
		return errArtifactDeliveryConflict
	}
	now := time.Now().UTC()
	// Coalesce repeated plain-text log uploads with the same filename on the same
	// task by updating the existing message to point at the newest file, keeping
	// the Inbox feed calm without losing the latest log contents.
	if foldRoomArtifacts && len(files) == 1 && isPlainTextLogArtifact(files[0].attachment.Name) && d.SourceMessageID != "" {
		if messages, err := s.projectStudioRepo.ListMessagesByRoomID(ctx, d.SourceRoomID); err == nil {
			for i := len(messages) - 1; i >= 0; i-- {
				msg := messages[i]
				if msg.ID == id || msg.ReplyToID == nil || *msg.ReplyToID != d.SourceMessageID {
					continue
				}
				text, attIDs := decodeAttachmentMessage(msg.Content)
				if text != "Files from this work session" || len(attIDs) != 1 {
					continue
				}
				if meta, _, err := loadAttachment(owner, attIDs[0]); err == nil && meta.Name == files[0].attachment.Name {
					msg.Content = content
					msg.UpdatedAt = now
					if uErr := s.projectStudioRepo.UpdateMessage(ctx, &msg); uErr == nil {
						s.publishInbox(d.SourceRoomID)
						return nil
					}
					break
				}
			}
		}
	}
	author := d.AssignedAgent
	if strings.HasPrefix(key, "task-visual-delivery:") {
		author = db.AgentIDCuan
	}
	m := &db.ProjectMessage{ID: id, RoomID: d.SourceRoomID, AuthorType: "agent", AuthorID: author, AuthorName: "Cuan", Content: content, ReplyToID: &d.SourceMessageID, CreatedAt: now, UpdatedAt: now}
	if err := s.projectStudioRepo.CreateMessage(ctx, m); err != nil {
		return err
	}
	if len(reusedIDs) == 0 && d.LatestAttempt != nil && s.taskSvc != nil && s.taskSvc.Store() != nil {
		attemptID := d.LatestAttempt.ID
		activityID := taskActivityID("task-files", d.ID, key)
		if err := s.taskSvc.Store().CreateActivity(ctx, &task.TaskActivity{ID: activityID, TaskID: d.ID, AttemptID: &attemptID, ActivityType: "work_files", Author: "Cuan", Message: content, CreatedAt: now}); err != nil {
			log.Printf("[artifacts] task=%s attempt=%s record work_files failed: %v", d.ID, attemptID, err)
		}
	}
	s.publishInbox(d.SourceRoomID)
	return nil
}
