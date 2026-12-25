package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/server/crmbroadcast"
)

type (
	broadcastHistoryStore      = crmbroadcast.HistoryStore
	CRMBroadcastLog            = crmbroadcast.CRMBroadcastLog
	BroadcastRecipient         = crmbroadcast.BroadcastRecipient
	BroadcastAudienceRequest   = crmbroadcast.BroadcastAudienceRequest
	BroadcastAudienceResponse  = crmbroadcast.BroadcastAudienceResponse
	BroadcastSendRequest      = crmbroadcast.BroadcastSendRequest
	BroadcastSendResponse     = crmbroadcast.BroadcastSendResponse
	BroadcastTagSummary       = crmbroadcast.BroadcastTagSummary
	CRMBroadcastSession       = crmbroadcast.CRMBroadcastSession
)

var inFlightBroadcasts = &crmbroadcast.InFlightBroadcasts

func newBroadcastHistoryStore() *broadcastHistoryStore { return crmbroadcast.NewHistoryStore() }

func (s *Server) crmBroadcastSvc() *crmbroadcast.Service {
	return &crmbroadcast.Service{
		DB:                      s.db,
		Cfg:                     s.cfg,
		History:                 s.broadcastHistory,
		Unsubscribes:            &s.broadcastUnsubscribes,
		HasInjectedResendClient: s.resendClient != nil,
		AccountOwner:            s.accountOwner,
		ListContacts: func(ctx context.Context) ([]crmbroadcast.Contact, error) {
			items, err := s.crmList(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]crmbroadcast.Contact, len(items))
			for i, c := range items {
				out[i] = crmbroadcast.Contact{ID: c.ID, Name: c.Name, Email: c.Email, Tags: c.Tags}
			}
			return out, nil
		},
		UnsubscribeMemoryContact: func(email string) {
			if s.crm == nil {
				return
			}
			s.crm.Lock()
			for id, c := range s.crm.contacts {
				if strings.EqualFold(c.Email, email) {
					hasUnsub := false
					for _, t := range c.Tags {
						if strings.EqualFold(crmbroadcast.NormalizeTagKey(t), "unsubscribed") {
							hasUnsub = true
							break
						}
					}
					if !hasUnsub {
						c.Tags = append(c.Tags, "unsubscribed")
						c.UpdatedAt = time.Now()
						s.crm.contacts[id] = c
					}
				}
			}
			s.crm.Unlock()
		},
		GetEmailSettings: func(ctx context.Context) (crmbroadcast.EmailSettings, error) {
			cfg, err := s.GetResendSettings(ctx)
			if err != nil {
				return crmbroadcast.EmailSettings{}, err
			}
			return crmbroadcast.EmailSettings{FromEmail: cfg.FromEmail, FromName: cfg.FromName}, nil
		},
		GetResendClient: s.ResendClient,
	}
}

func (s *Server) generateUnsubscribeToken(email string) string {
	return s.crmBroadcastSvc().GenerateUnsubscribeToken(email)
}
func (s *Server) handleBroadcastTags(w http.ResponseWriter, r *http.Request) {
	s.crmBroadcastSvc().HandleBroadcastTags(w, r)
}
func (s *Server) handleBroadcastAudience(w http.ResponseWriter, r *http.Request) {
	s.crmBroadcastSvc().HandleBroadcastAudience(w, r)
}
func (s *Server) handleBroadcastSend(w http.ResponseWriter, r *http.Request) {
	s.crmBroadcastSvc().HandleBroadcastSend(w, r)
}
func (s *Server) handleBroadcastUnsubscribe(w http.ResponseWriter, r *http.Request) {
	s.crmBroadcastSvc().HandleBroadcastUnsubscribe(w, r)
}
func (s *Server) handleBroadcastHistory(w http.ResponseWriter, r *http.Request) {
	s.crmBroadcastSvc().HandleBroadcastHistory(w, r)
}
func (s *Server) handleBroadcastHistoryDetail(w http.ResponseWriter, r *http.Request) {
	s.crmBroadcastSvc().HandleBroadcastHistoryDetail(w, r)
}
