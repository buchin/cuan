package domainapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	cuanDB "github.com/buchin/cuan/internal/db"
	"github.com/buchin/cuan/internal/deployer"
	"github.com/buchin/cuan/internal/domain"
)

// Handler exposes custom domain registration, DNS verification, and route lifecycle handlers.
type Handler struct {
	DomainRepo     cuanDB.DomainRepository
	DNSVerifier    *domain.DNSVerifier
	DeployerDriver deployer.DeployDriver
	ServerRepo     cuanDB.ServerRepository
	CaddyRouter    *deployer.CaddyRouter
	BaseDomain     string
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func respondJSONError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]string{"error": message})
}

// CreateCustomDomainRequest defines the payload for registering a custom domain to a deployment.
type CreateCustomDomainRequest struct {
	Domain string `json:"domain"`
}

// DNSInstructionDetail describes the DNS record to configure at registrar / DNS provider.
type DNSInstructionDetail struct {
	Type        string `json:"type"`                  // "CNAME", "TXT", "A"
	Name        string `json:"name"`                  // Hostname or Subdomain
	Target      string `json:"target,omitempty"`      // Target value for CNAME / A
	Value       string `json:"value,omitempty"`       // Content value for TXT
	TTL         int    `json:"ttl,omitempty"`         // Suggested TTL in seconds
	Description string `json:"description,omitempty"` // User guidance
}

// CustomDomainInstructions packages actionable DNS setup guidance for users.
type CustomDomainInstructions struct {
	CNAME DNSInstructionDetail `json:"cname"`
	TXT   DNSInstructionDetail `json:"txt"`
	A     DNSInstructionDetail `json:"a"`
}

// BuildDNSInstructions generates DNS configuration instructions based on canonical host settings.
func (h *Handler) BuildDNSInstructions(domainName, verificationToken string) CustomDomainInstructions {
	canonicalHost := "cuan.app"
	if h.BaseDomain != "" {
		canonicalHost = h.BaseDomain
	}

	targetIP := "127.0.0.1"
	if h.DNSVerifier != nil && len(h.DNSVerifier.TargetIPs()) > 0 {
		targetIP = h.DNSVerifier.TargetIPs()[0]
	}

	return CustomDomainInstructions{
		CNAME: DNSInstructionDetail{
			Type:        "CNAME",
			Name:        domainName,
			Target:      canonicalHost,
			TTL:         300,
			Description: fmt.Sprintf("Point CNAME record for %s to %s", domainName, canonicalHost),
		},
		TXT: DNSInstructionDetail{
			Type:        "TXT",
			Name:        "_cuan-challenge." + domainName,
			Value:       verificationToken,
			TTL:         300,
			Description: fmt.Sprintf("Set TXT record at _cuan-challenge.%s for domain ownership verification", domainName),
		},
		A: DNSInstructionDetail{
			Type:        "A",
			Name:        domainName,
			Target:      targetIP,
			TTL:         300,
			Description: fmt.Sprintf("Point A record to %s (alternative for apex domain with CNAME flattening)", targetIP),
		},
	}
}

// CreateDeploymentDomain registers a new custom domain for an existing deployment.
func (h *Handler) CreateDeploymentDomain(w http.ResponseWriter, r *http.Request) {
	if h.DomainRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "domain repository is unavailable")
		return
	}

	deploymentID := chi.URLParam(r, "id")
	if strings.TrimSpace(deploymentID) == "" {
		respondJSONError(w, http.StatusBadRequest, "deployment id is required")
		return
	}

	if h.DeployerDriver != nil {
		dep, err := h.DeployerDriver.Get(r.Context(), deploymentID)
		if err != nil {
			if errors.Is(err, deployer.ErrDeploymentNotFound) {
				respondJSONError(w, http.StatusNotFound, "deployment not found")
				return
			}
			respondJSONError(w, http.StatusInternalServerError, "failed to verify deployment: "+err.Error())
			return
		}
		if dep == nil {
			respondJSONError(w, http.StatusNotFound, "deployment not found")
			return
		}
	}

	var req CreateCustomDomainRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid json request body: "+err.Error())
		return
	}

	domainName := cuanDB.NormalizeDomain(req.Domain)
	if err := cuanDB.ValidateDomain(domainName); err != nil {
		respondJSONError(w, http.StatusBadRequest, "invalid domain name: "+err.Error())
		return
	}

	existing, err := h.DomainRepo.GetCustomDomainByDomain(r.Context(), domainName)
	if err == nil && existing != nil {
		respondJSONError(w, http.StatusConflict, fmt.Sprintf("custom domain '%s' is already registered", domainName))
		return
	} else if err != nil && !errors.Is(err, cuanDB.ErrDomainNotFound) {
		respondJSONError(w, http.StatusInternalServerError, "failed to check domain uniqueness: "+err.Error())
		return
	}

	customDomain := &cuanDB.CustomDomain{
		DeploymentID: deploymentID,
		Domain:       domainName,
		DNSStatus:    "pending",
		SSLStatus:    "pending",
	}

	if err := h.DomainRepo.CreateCustomDomain(r.Context(), customDomain); err != nil {
		if errors.Is(err, cuanDB.ErrDuplicateDomain) {
			respondJSONError(w, http.StatusConflict, fmt.Sprintf("custom domain '%s' already exists", domainName))
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to register custom domain: "+err.Error())
		return
	}

	instructions := h.BuildDNSInstructions(customDomain.Domain, customDomain.VerificationToken)

	respondJSON(w, http.StatusCreated, map[string]any{
		"status":       "success",
		"message":      "custom domain registered successfully",
		"domain":       customDomain.ToDTO(),
		"instructions": instructions,
	})
}

// ListDeploymentDomains retrieves all custom domains associated with a specific deployment.
func (h *Handler) ListDeploymentDomains(w http.ResponseWriter, r *http.Request) {
	if h.DomainRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "domain repository is unavailable")
		return
	}

	deploymentID := chi.URLParam(r, "id")
	if strings.TrimSpace(deploymentID) == "" {
		respondJSONError(w, http.StatusBadRequest, "deployment id is required")
		return
	}

	if h.DeployerDriver != nil {
		dep, err := h.DeployerDriver.Get(r.Context(), deploymentID)
		if err != nil {
			if errors.Is(err, deployer.ErrDeploymentNotFound) {
				respondJSONError(w, http.StatusNotFound, "deployment not found")
				return
			}
			respondJSONError(w, http.StatusInternalServerError, "failed to verify deployment: "+err.Error())
			return
		}
		if dep == nil {
			respondJSONError(w, http.StatusNotFound, "deployment not found")
			return
		}
	}

	domains, err := h.DomainRepo.ListCustomDomainsByDeploymentID(r.Context(), deploymentID)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to list custom domains: "+err.Error())
		return
	}

	dtos := make([]cuanDB.CustomDomainDTO, 0, len(domains))
	for _, cd := range domains {
		dtos = append(dtos, cd.ToDTO())
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":        "success",
		"deployment_id": deploymentID,
		"domains":       dtos,
		"count":         len(dtos),
	})
}

// ListDomains retrieves custom domains across the platform, optionally filtered by deployment_id.
func (h *Handler) ListDomains(w http.ResponseWriter, r *http.Request) {
	if h.DomainRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "domain repository is unavailable")
		return
	}

	deploymentID := r.URL.Query().Get("deployment_id")
	var domains []cuanDB.CustomDomain
	var err error

	if strings.TrimSpace(deploymentID) != "" {
		domains, err = h.DomainRepo.ListCustomDomainsByDeploymentID(r.Context(), deploymentID)
	} else {
		domains, err = h.DomainRepo.ListAllCustomDomains(r.Context())
	}

	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "failed to query custom domains: "+err.Error())
		return
	}

	dtos := make([]cuanDB.CustomDomainDTO, 0, len(domains))
	for _, cd := range domains {
		dtos = append(dtos, cd.ToDTO())
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":  "success",
		"domains": dtos,
		"count":   len(dtos),
	})
}

// GetDomain retrieves metadata and instructions for a specific custom domain by its ID.
func (h *Handler) GetDomain(w http.ResponseWriter, r *http.Request) {
	if h.DomainRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "domain repository is unavailable")
		return
	}

	id := chi.URLParam(r, "id")
	if strings.TrimSpace(id) == "" {
		respondJSONError(w, http.StatusBadRequest, "domain id is required")
		return
	}

	cd, err := h.DomainRepo.GetCustomDomainByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, cuanDB.ErrDomainNotFound) {
			respondJSONError(w, http.StatusNotFound, "custom domain not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to get custom domain: "+err.Error())
		return
	}

	instructions := h.BuildDNSInstructions(cd.Domain, cd.VerificationToken)

	respondJSON(w, http.StatusOK, map[string]any{
		"status":       "success",
		"domain":       cd.ToDTO(),
		"instructions": instructions,
	})
}

// VerifyDomain triggers an instant DNS verification probe for the specified domain.
func (h *Handler) VerifyDomain(w http.ResponseWriter, r *http.Request) {
	if h.DomainRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "domain repository is unavailable")
		return
	}
	if h.DNSVerifier == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "dns verification engine is not configured")
		return
	}

	id := chi.URLParam(r, "id")
	if strings.TrimSpace(id) == "" {
		respondJSONError(w, http.StatusBadRequest, "domain id is required")
		return
	}

	cd, err := h.DomainRepo.GetCustomDomainByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, cuanDB.ErrDomainNotFound) {
			respondJSONError(w, http.StatusNotFound, "custom domain not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to query custom domain: "+err.Error())
		return
	}

	result, verifyErr := h.DNSVerifier.VerifyDomain(r.Context(), cd.Domain, cd.VerificationToken)
	now := time.Now().UTC()

	if verifyErr != nil {
		_ = h.DomainRepo.UpdateCustomDomainStatus(r.Context(), cd.ID, "failed", cd.SSLStatus, &now)
		cd.DNSStatus = "failed"
		cd.LastCheckedAt = &now

		respondJSON(w, http.StatusOK, map[string]any{
			"status":     "failed",
			"verified":   false,
			"dns_status": "failed",
			"domain":     cd.ToDTO(),
			"error":      verifyErr.Error(),
			"message":    "dns query execution error: " + verifyErr.Error(),
		})
		return
	}

	if result.Verified {
		if err := h.DomainRepo.UpdateCustomDomainStatus(r.Context(), cd.ID, "verified", cd.SSLStatus, &now); err != nil {
			respondJSONError(w, http.StatusInternalServerError, "failed to update domain status: "+err.Error())
			return
		}
		cd.DNSStatus = "verified"
		cd.LastCheckedAt = &now

		var routeRegistered bool
		if h.CaddyRouter != nil && h.DeployerDriver != nil {
			dep, depErr := h.DeployerDriver.Get(r.Context(), cd.DeploymentID)
			if depErr == nil && dep != nil {
				target := deployer.LocalTarget(dep.InternalPort)
				if dep.ServerID != "" && h.ServerRepo != nil {
					srv, srvErr := h.ServerRepo.GetByID(r.Context(), dep.ServerID)
					if srvErr == nil && srv != nil && srv.Host != "" {
						target = deployer.RemoteTarget(srv.Host, dep.InternalPort)
					}
				}
				if routeErr := h.CaddyRouter.AddCustomDomainRoute(r.Context(), cd.Domain, target); routeErr == nil {
					routeRegistered = true
				}
			}
		}

		respondJSON(w, http.StatusOK, map[string]any{
			"status":           "success",
			"verified":         true,
			"dns_status":       "verified",
			"domain":           cd.ToDTO(),
			"result":           result,
			"route_registered": routeRegistered,
			"message":          result.Message,
		})
		return
	}

	_ = h.DomainRepo.UpdateCustomDomainStatus(r.Context(), cd.ID, "failed", cd.SSLStatus, &now)
	cd.DNSStatus = "failed"
	cd.LastCheckedAt = &now

	respondJSON(w, http.StatusOK, map[string]any{
		"status":     "failed",
		"verified":   false,
		"dns_status": "failed",
		"domain":     cd.ToDTO(),
		"result":     result,
		"message":    result.Message,
	})
}

// DeleteDomain removes a custom domain from the repository and tears down its dynamic Caddy route.
func (h *Handler) DeleteDomain(w http.ResponseWriter, r *http.Request) {
	if h.DomainRepo == nil {
		respondJSONError(w, http.StatusServiceUnavailable, "domain repository is unavailable")
		return
	}

	id := chi.URLParam(r, "id")
	if strings.TrimSpace(id) == "" {
		respondJSONError(w, http.StatusBadRequest, "domain id is required")
		return
	}

	cd, err := h.DomainRepo.GetCustomDomainByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, cuanDB.ErrDomainNotFound) {
			respondJSONError(w, http.StatusNotFound, "custom domain not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to query custom domain: "+err.Error())
		return
	}

	if h.CaddyRouter != nil {
		_ = h.CaddyRouter.RemoveCustomDomainRoute(r.Context(), cd.Domain)
	}

	if err := h.DomainRepo.DeleteCustomDomain(r.Context(), id); err != nil {
		if errors.Is(err, cuanDB.ErrDomainNotFound) {
			respondJSONError(w, http.StatusNotFound, "custom domain not found")
			return
		}
		respondJSONError(w, http.StatusInternalServerError, "failed to delete custom domain: "+err.Error())
		return
	}

	respondJSON(w, http.StatusOK, map[string]any{
		"status":  "success",
		"message": "custom domain deleted successfully",
		"domain":  cd.Domain,
	})
}
