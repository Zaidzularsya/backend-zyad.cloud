package service

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/organization/dto"
	"zyad.cloud/internal/modules/organization/model"
	"zyad.cloud/internal/modules/organization/repository"
)

const domainSSLProbeTimeout = 8 * time.Second

var (
	domainCarrierGradeNAT = netip.MustParsePrefix("100.64.0.0/10")
	domainBenchmarkRange  = netip.MustParsePrefix("198.18.0.0/15")
	errDomainNonPublicIP  = errors.New("domain resolves to a non-public IP address")
)

// DomainSSLUpdater persists SSL verification state on organization_domains.
type DomainSSLUpdater interface {
	UpdateSSL(context.Context, string, string, repository.UpdateDomainSSLParams) (model.OrganizationDomain, error)
}

// DomainSSLProbe dials a custom domain over HTTPS and returns its leaf certificate expiry.
type DomainSSLProbe func(ctx context.Context, host string) (time.Time, error)

func WithDomainSSLUpdater(updater DomainSSLUpdater) DomainServiceOption {
	return func(service *DomainService) {
		service.sslUpdater = updater
	}
}

func WithDomainDNSTargets(cnameTarget, aTarget string, tlsEnabled bool) DomainServiceOption {
	return func(service *DomainService) {
		service.cnameTarget = normalizeDomainHost(cnameTarget)
		service.aTarget = strings.TrimSpace(aTarget)
		service.tlsEnabled = tlsEnabled
	}
}

func WithDomainSSLProbe(probe DomainSSLProbe) DomainServiceOption {
	return func(service *DomainService) {
		service.sslProbe = probe
	}
}

func (s *DomainService) DNSTargets() dto.DomainDNSTargetsResponse {
	return dto.DomainDNSTargetsResponse{
		CNAMETarget: s.cnameTarget,
		ATarget:     s.aTarget,
		TLSEnabled:  s.tlsEnabled,
	}
}

// CheckSSL performs an SSRF-safe TLS handshake to an active custom domain,
// triggering On-Demand TLS issuance when DNS already points to the platform
// proxy, and stores the resulting ssl_status and expiry.
func (s *DomainService) CheckSSL(
	ctx context.Context,
	organizationID string,
	domainID string,
) (dto.DomainResponse, error) {
	if !validUUID(organizationID) || !validUUID(domainID) {
		return dto.DomainResponse{}, validationError("organization_id and domain_id must be valid UUIDs")
	}
	domain, err := s.store.FindByID(ctx, strings.TrimSpace(organizationID), strings.TrimSpace(domainID))
	if err != nil {
		return dto.DomainResponse{}, mapDomainError("DOMAIN_QUERY_FAILED", "failed to get organization domain", err)
	}
	if domain.Type != model.DomainTypeCustom {
		return dto.DomainResponse{}, validationError("SSL check only applies to custom domains")
	}
	if domain.Status != model.DomainStatusActive {
		return dto.DomainResponse{}, coreerrors.New(
			"DOMAIN_NOT_ACTIVE",
			"verify domain DNS ownership before checking SSL",
			http.StatusConflict,
		)
	}
	if s.sslUpdater == nil {
		return dto.DomainResponse{}, coreerrors.New(
			"DOMAIN_SSL_UNAVAILABLE",
			"SSL checker is not configured",
			http.StatusServiceUnavailable,
		)
	}
	probe := s.sslProbe
	if probe == nil {
		probe = probePublicDomainTLS
	}

	now := s.now().UTC()
	expiresAt, probeErr := probe(ctx, domain.CanonicalHost)
	params := repository.UpdateDomainSSLParams{UpdatedAt: now}
	if probeErr == nil {
		params.Status = model.DomainSSLStatusActive
		params.ExpiresAt = &expiresAt
	} else {
		params.Status = model.DomainSSLStatusFailed
		params.Error = sanitizeSSLError(probeErr)
	}
	updated, err := s.sslUpdater.UpdateSSL(ctx, strings.TrimSpace(organizationID), strings.TrimSpace(domainID), params)
	if err != nil {
		return dto.DomainResponse{}, mapDomainError("DOMAIN_SSL_UPDATE_FAILED", "failed to update domain SSL status", err)
	}
	return domainResponse(updated), nil
}

func isPublicDomainIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() &&
		!addr.IsPrivate() &&
		!addr.IsLoopback() &&
		!addr.IsLinkLocalUnicast() &&
		!addr.IsLinkLocalMulticast() &&
		!addr.IsUnspecified() &&
		!domainCarrierGradeNAT.Contains(addr) &&
		!domainBenchmarkRange.Contains(addr)
}

// probePublicDomainTLS verifies that every dialed address is public (SSRF guard)
// and completes a verified TLS handshake for host:443.
func probePublicDomainTLS(ctx context.Context, host string) (time.Time, error) {
	probeCtx, cancel := context.WithTimeout(ctx, domainSSLProbeTimeout)
	defer cancel()

	addrs, err := net.DefaultResolver.LookupNetIP(probeCtx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return time.Time{}, errors.New("DNS domain belum mengarah ke server publik")
	}
	for _, a := range addrs {
		if !isPublicDomainIP(a) {
			return time.Time{}, errDomainNonPublicIP
		}
	}

	dialer := &net.Dialer{
		Timeout: domainSSLProbeTimeout,
		Control: func(_, address string, _ syscall.RawConn) error {
			ipStr, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			addr, err := netip.ParseAddr(ipStr)
			if err != nil || !isPublicDomainIP(addr) {
				return errDomainNonPublicIP
			}
			return nil
		},
	}
	tlsDialer := &tls.Dialer{
		NetDialer: dialer,
		Config: &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		},
	}
	conn, err := tlsDialer.DialContext(probeCtx, "tcp", net.JoinHostPort(host, "443"))
	if err != nil {
		return time.Time{}, fmt.Errorf("TLS handshake gagal: %w", err)
	}
	defer conn.Close()

	state := conn.(*tls.Conn).ConnectionState()
	if len(state.PeerCertificates) == 0 {
		return time.Time{}, errors.New("sertifikat TLS tidak ditemukan")
	}
	return state.PeerCertificates[0].NotAfter.UTC(), nil
}

func sanitizeSSLError(err error) string {
	switch {
	case errors.Is(err, errDomainNonPublicIP):
		return "Domain mengarah ke alamat non-publik yang tidak diizinkan."
	case errors.Is(err, context.DeadlineExceeded):
		return "Waktu koneksi HTTPS habis. Pastikan A/CNAME sudah mengarah ke server dan port 443 terbuka."
	default:
		msg := strings.TrimSpace(err.Error())
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return msg
	}
}
