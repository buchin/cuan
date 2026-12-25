package server

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/buchin/cuan/internal/server/taste"
)

type (
	tasteStore                     = taste.Store
	TasteCategory                  = taste.TasteCategory
	TasteCandidateStatus           = taste.TasteCandidateStatus
	TasteItem                      = taste.TasteItem
	TasteCandidate                 = taste.TasteCandidate
	TasteProfile                   = taste.TasteProfile
	TasteConfig                    = taste.TasteConfig
	TasteQuotaResponse             = taste.TasteQuotaResponse
	ReflectTasteRequest            = taste.ReflectTasteRequest
	ReflectTasteResponse           = taste.ReflectTasteResponse
	GroundingTaste                 = taste.GroundingTaste
	SessionGroundingTastesResponse = taste.SessionGroundingTastesResponse
)

const (
	TasteCategoryBrand            = taste.TasteCategoryBrand
	TasteCategoryTechnical        = taste.TasteCategoryTechnical
	MaxTasteItemsPerCategory      = taste.MaxTasteItemsPerCategory
	MaxTasteCandidates            = taste.MaxTasteCandidates
	TasteCandidateStatusSuggested = taste.TasteCandidateStatusSuggested
	TasteCandidateStatusPending   = taste.TasteCandidateStatusPending
	TasteCandidateStatusAccepted  = taste.TasteCandidateStatusAccepted
	TasteCandidateStatusDismissed = taste.TasteCandidateStatusDismissed
)

var (
	ErrTasteItemNotFound      = taste.ErrTasteItemNotFound
	ErrTasteCandidateNotFound = taste.ErrTasteCandidateNotFound
)

type tasteMemberKey = taste.MemberKey

func normalizeCategory(cat string) (string, error) { return taste.NormalizeCategory(cat) }

func newTasteStore() *tasteStore { return taste.NewStore(ownerPreferencesPath) }

func (s *Server) tasteSvc() *taste.Service {
	return &taste.Service{
		Store:                   s.taste,
		ProjectStudioRepo:       s.projectStudioRepo,
		MessageGrounding:        &s.messageGrounding,
		AccountOwner:            s.accountOwner,
		OperatorPreferenceText:  operatorPreferenceText,
		DecodeRegenerateReplyID: decodeRegenerateReplyID,
		DurablePreferenceCue:    durablePreferenceCue.MatchString,
	}
}

func (s *Server) getTasteProfile(owner string) (TasteProfile, error) {
	return s.tasteSvc().GetTasteProfile(owner)
}
func (s *Server) createTasteItem(owner, category, topic, content string) (TasteItem, error) {
	return s.tasteSvc().CreateTasteItem(owner, category, topic, content)
}
func (s *Server) updateTasteItem(owner, id string, category, topic, content *string) (TasteItem, error) {
	return s.tasteSvc().UpdateTasteItem(owner, id, category, topic, content)
}
func (s *Server) deleteTasteItem(owner, id string) error {
	return s.tasteSvc().DeleteTasteItem(owner, id)
}
func (s *Server) resetTasteProfile(owner string) (TasteProfile, error) {
	return s.tasteSvc().ResetTasteProfile(owner)
}
func (s *Server) formatBrandTastePrompt(ctx context.Context) string {
	return s.tasteSvc().FormatBrandTastePrompt(ctx)
}
func (s *Server) FormatBrandTastePrompt(ctx context.Context) string {
	return s.tasteSvc().FormatBrandTastePrompt(ctx)
}
func (s *Server) formatTechnicalTastePrompt(ctx context.Context) string {
	return s.tasteSvc().FormatTechnicalTastePrompt(ctx)
}
func (s *Server) FormatTechnicalTastePrompt(ctx context.Context) string {
	return s.tasteSvc().FormatTechnicalTastePrompt(ctx)
}
func (s *Server) getTasteCandidates(owner string, filterStatus ...string) ([]TasteCandidate, error) {
	return s.tasteSvc().GetTasteCandidates(owner, filterStatus...)
}
func ExtractTasteCandidates(text string, activeItems []TasteItem, existingCandidates []TasteCandidate, fallbackCategory ...string) []TasteCandidate {
	return taste.ExtractTasteCandidates(text, activeItems, existingCandidates, fallbackCategory...)
}

func WithTasteGroundingCapture(ctx context.Context, sink *[]GroundingTaste) context.Context {
	return taste.WithTasteGroundingCapture(ctx, sink)
}

func (s *Server) updateTasteConfig(owner string, enabled *bool, threshold *float64) (TasteConfig, error) {
	return s.tasteSvc().UpdateTasteConfig(owner, enabled, threshold)
}

func (s *Server) getTasteConfig(owner string) TasteConfig {
	return s.tasteSvc().GetTasteConfig(owner)
}
func (s *Server) reflectTaste(ctx context.Context, owner string, req ReflectTasteRequest) ([]TasteCandidate, error) {
	return s.tasteSvc().ReflectTaste(ctx, owner, req)
}
func (s *Server) FormatBrandTastePromptWithGrounding(ctx context.Context) (string, []GroundingTaste) {
	return s.tasteSvc().FormatBrandTastePromptWithGrounding(ctx)
}
func (s *Server) FormatTechnicalTastePromptWithGrounding(ctx context.Context) (string, []GroundingTaste) {
	return s.tasteSvc().FormatTechnicalTastePromptWithGrounding(ctx)
}
func (s *Server) ActiveBrandGroundingTastes(ctx context.Context) []GroundingTaste {
	return s.tasteSvc().ActiveBrandGroundingTastes(ctx)
}
func (s *Server) ActiveTechnicalGroundingTastes(ctx context.Context) []GroundingTaste {
	return s.tasteSvc().ActiveTechnicalGroundingTastes(ctx)
}
func (s *Server) ActiveGroundingTastes(ctx context.Context) []GroundingTaste {
	return s.tasteSvc().ActiveGroundingTastes(ctx)
}
func (s *Server) ActiveBrandGroundingTastesForOwner(owner string) []GroundingTaste {
	return s.tasteSvc().ActiveBrandGroundingTastesForOwner(owner)
}
func (s *Server) ActiveTechnicalGroundingTastesForOwner(owner string) []GroundingTaste {
	return s.tasteSvc().ActiveTechnicalGroundingTastesForOwner(owner)
}
func (s *Server) ActiveGroundingTastesForOwner(owner string) []GroundingTaste {
	return s.tasteSvc().ActiveGroundingTastesForOwner(owner)
}
func (s *Server) RecordMessageGrounding(messageID string, tastes []GroundingTaste) {
	s.tasteSvc().RecordMessageGrounding(messageID, tastes)
}
func (s *Server) GetMessageGrounding(messageID string) ([]GroundingTaste, bool) {
	return s.tasteSvc().GetMessageGrounding(messageID)
}
func (s *Server) activeBrandGroundingTastesForRoom(ctx context.Context, roomID string) []GroundingTaste {
	return s.tasteSvc().ActiveBrandGroundingTastesForRoom(ctx, roomID)
}
func (s *Server) InspectActiveGroundingTastes(ctx context.Context, sessionID string) (*SessionGroundingTastesResponse, error) {
	return s.tasteSvc().InspectActiveGroundingTastes(ctx, sessionID)
}
func (s *Server) GetActiveGroundingTastesForSession(ctx context.Context, sessionID string) ([]GroundingTaste, error) {
	return s.tasteSvc().GetActiveGroundingTastesForSession(ctx, sessionID)
}
func (s *Server) GetActiveBrandGroundingTastesForSession(ctx context.Context, sessionID string) ([]GroundingTaste, error) {
	return s.tasteSvc().GetActiveBrandGroundingTastesForSession(ctx, sessionID)
}
func (s *Server) registerTasteRoutes(r chi.Router) {
	s.tasteSvc().RegisterTasteRoutes(r)
}
func (s *Server) handleGetConversationTasteGrounding(w http.ResponseWriter, r *http.Request) {
	s.tasteSvc().HandleGetConversationTasteGrounding(w, r)
}
