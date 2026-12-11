package server

import "context"

// visitorAttachmentOwner attributes visitor-uploaded files to the platform
// owner. Visitor uploads carry no authenticated owner and no room context
// at upload time (the file is stored under the shared "visitor" root and
// only gains a room when a message references it), so the inventory row
// uses the single configured owner as its owner_id. Returns "" when no
// owner is configured; callers then skip the inventory write instead of
// failing a public upload over an unattributable row.
func (s *Server) visitorAttachmentOwner(ctx context.Context) string {
	if s.authSvc == nil {
		return ""
	}
	ownerID, err := s.authSvc.OwnerID(ctx)
	if err != nil {
		return ""
	}
	return ownerID
}
