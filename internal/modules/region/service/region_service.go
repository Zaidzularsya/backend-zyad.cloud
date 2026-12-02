package service

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"zyad.cloud/internal/modules/region/domain"
)

// RegionWithAncestors is a region plus the names of its regency and province.
type RegionWithAncestors = domain.RegionWithAncestors

// Repository reads the global regions reference table.
type Repository interface {
	// Children returns active direct children of parentCode ordered by name; "" lists provinces.
	Children(ctx context.Context, parentCode string) ([]domain.Region, error)
	// Search returns active regions of level whose name_normalized contains query (already
	// normalized): prefix matches first, then by name.
	Search(ctx context.Context, query string, level domain.Level, limit int) ([]domain.RegionWithAncestors, error)
	FindByCode(ctx context.Context, code string) (domain.RegionWithAncestors, bool, error)
	// ActiveDistrictCodes returns the subset of codes that are active districts, in one query.
	ActiveDistrictCodes(ctx context.Context, codes []string) ([]string, error)
	// ActiveRegions returns every active region (all levels) for the in-process resolve index.
	ActiveRegions(ctx context.Context) ([]domain.Region, error)
}

const (
	DefaultSearchLimit   = 20
	MaxSearchLimit       = 50
	MaxResolveCandidates = 5

	ResolveStatusMatched   = "matched"
	ResolveStatusAmbiguous = "ambiguous"
	ResolveStatusNotFound  = "not_found"

	// Edit distance allowed in stage 2 of Resolve.
	fuzzyDistanceScoped   = 2
	fuzzyDistanceUnscoped = 1
	// indexTTL bounds how long a dataset update takes to reach Resolve without a restart.
	indexTTL = time.Hour
)

// districtCodePattern: dotted Kemendagri district code (32.16.09).
var districtCodePattern = regexp.MustCompile(`^[0-9]{2}\.[0-9]{2}\.[0-9]{2}$`)

// ResolveInput is free text from the phone's reverse geocoder. Coordinates are never accepted.
type ResolveInput struct {
	Province string
	Regency  string
	District string
}

type ResolveCandidate struct {
	RegionWithAncestors
	Score float64
}

type ResolveResult struct {
	Status     string
	Candidates []ResolveCandidate
}

type RegionService struct {
	repo Repository
	now  func() time.Time

	mu       sync.Mutex
	index    *regionIndex
	loadedAt time.Time
}

func NewRegionService(repo Repository) *RegionService {
	return &RegionService{repo: repo, now: time.Now}
}

func (s *RegionService) Children(ctx context.Context, parentCode string) ([]domain.Region, error) {
	return s.repo.Children(ctx, strings.TrimSpace(parentCode))
}

// Search normalizes q for the requested level (default district) and never queries the
// database with an empty term.
func (s *RegionService) Search(ctx context.Context, q string, level domain.Level, limit int) ([]RegionWithAncestors, error) {
	if level == "" {
		level = domain.LevelDistrict
	}
	query := domain.Normalize(level, q)
	if query == "" {
		return []RegionWithAncestors{}, nil
	}
	return s.repo.Search(ctx, query, level, clampLimit(limit))
}

func clampLimit(limit int) int {
	switch {
	case limit <= 0:
		return DefaultSearchLimit
	case limit > MaxSearchLimit:
		return MaxSearchLimit
	default:
		return limit
	}
}

// ValidateDistrict returns the region when code is an existing, active district;
// otherwise domain.ErrRegionNotDistrict (never a database error for malformed input).
func (s *RegionService) ValidateDistrict(ctx context.Context, code string) (RegionWithAncestors, error) {
	code = strings.TrimSpace(code)
	if !districtCodePattern.MatchString(code) {
		return RegionWithAncestors{}, domain.ErrRegionNotDistrict
	}
	r, found, err := s.repo.FindByCode(ctx, code)
	if err != nil {
		return RegionWithAncestors{}, err
	}
	if !found || r.Level != domain.LevelDistrict || !r.Active {
		return RegionWithAncestors{}, domain.ErrRegionNotDistrict
	}
	return r, nil
}

// ValidateDistricts checks that every code is an existing, active district with one
// database query. The first rejected code (in input order) is returned as
// *domain.InvalidRegionCodeError, which unwraps to domain.ErrRegionNotDistrict. Codes are
// expected trimmed; malformed codes are rejected before the query.
func (s *RegionService) ValidateDistricts(ctx context.Context, codes []string) error {
	for _, code := range codes {
		if !districtCodePattern.MatchString(code) {
			return &domain.InvalidRegionCodeError{Code: code}
		}
	}
	if len(codes) == 0 {
		return nil
	}
	found, err := s.repo.ActiveDistrictCodes(ctx, codes)
	if err != nil {
		return err
	}
	active := make(map[string]bool, len(found))
	for _, c := range found {
		active[c] = true
	}
	for _, code := range codes {
		if !active[code] {
			return &domain.InvalidRegionCodeError{Code: code}
		}
	}
	return nil
}

// Resolve maps geocoder text to district candidates (spec §5.4). Province and regency are
// soft hints: recognized ones narrow the scope, unrecognized ones are ignored.
// Stage 1 is an exact normalized-name match in scope; stage 2 tolerates edit distance ≤ 2
// inside a recognized scope, ≤ 1 nationwide.
func (s *RegionService) Resolve(ctx context.Context, in ResolveInput) (ResolveResult, error) {
	district := domain.Normalize(domain.LevelDistrict, in.District)
	if district == "" {
		return notFound(), nil
	}
	idx, err := s.loadIndex(ctx)
	if err != nil {
		return ResolveResult{}, err
	}

	provinceCode := idx.matchProvince(in.Province)
	regencies := idx.matchRegencies(in.Regency, provinceCode)
	inScope := func(d *domain.Region) bool {
		switch {
		case len(regencies) > 0:
			return regencies[d.ParentCode]
		case provinceCode != "":
			regency, ok := idx.byCode[d.ParentCode]
			return ok && regency.ParentCode == provinceCode
		default:
			return true
		}
	}
	scoped := len(regencies) > 0 || provinceCode != ""

	var candidates []ResolveCandidate
	for _, d := range idx.districts {
		if d.NameNormalized == district && inScope(d) {
			candidates = append(candidates, ResolveCandidate{RegionWithAncestors: idx.withAncestors(d), Score: 1})
		}
	}
	if len(candidates) == 0 {
		maxDistance := fuzzyDistanceUnscoped
		if scoped {
			maxDistance = fuzzyDistanceScoped
		}
		// Short names would match too many districts; allow roughly one edit per four runes.
		maxDistance = min(maxDistance, utf8.RuneCountInString(district)/4)
		if maxDistance > 0 {
			for _, d := range idx.districts {
				if !inScope(d) {
					continue
				}
				if dist := domain.EditDistance(district, d.NameNormalized); dist <= maxDistance {
					longest := max(utf8.RuneCountInString(district), utf8.RuneCountInString(d.NameNormalized))
					candidates = append(candidates, ResolveCandidate{
						RegionWithAncestors: idx.withAncestors(d),
						Score:               1 - float64(dist)/float64(longest),
					})
				}
			}
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Code < b.Code
	})
	switch len(candidates) {
	case 0:
		return notFound(), nil
	case 1:
		return ResolveResult{Status: ResolveStatusMatched, Candidates: candidates}, nil
	default:
		if len(candidates) > MaxResolveCandidates {
			candidates = candidates[:MaxResolveCandidates]
		}
		return ResolveResult{Status: ResolveStatusAmbiguous, Candidates: candidates}, nil
	}
}

func notFound() ResolveResult {
	return ResolveResult{Status: ResolveStatusNotFound, Candidates: []ResolveCandidate{}}
}

// loadIndex keeps the whole active dataset (~7.8k rows) in memory for Resolve, refreshed
// after indexTTL. Failures are not cached.
func (s *RegionService) loadIndex(ctx context.Context) (*regionIndex, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.index != nil && s.now().Sub(s.loadedAt) < indexTTL {
		return s.index, nil
	}
	regions, err := s.repo.ActiveRegions(ctx)
	if err != nil {
		return nil, fmt.Errorf("load regions index: %w", err)
	}
	s.index = newRegionIndex(regions)
	s.loadedAt = s.now()
	return s.index, nil
}

type regionIndex struct {
	byCode          map[string]*domain.Region
	provincesByName map[string]string // normalized name -> code
	regenciesByName map[string][]*domain.Region
	districts       []*domain.Region
}

func newRegionIndex(regions []domain.Region) *regionIndex {
	idx := &regionIndex{
		byCode:          make(map[string]*domain.Region, len(regions)),
		provincesByName: map[string]string{},
		regenciesByName: map[string][]*domain.Region{},
	}
	for i := range regions {
		r := &regions[i]
		idx.byCode[r.Code] = r
		switch r.Level {
		case domain.LevelProvince:
			idx.provincesByName[r.NameNormalized] = r.Code
		case domain.LevelRegency:
			idx.regenciesByName[r.NameNormalized] = append(idx.regenciesByName[r.NameNormalized], r)
		case domain.LevelDistrict:
			idx.districts = append(idx.districts, r)
		}
	}
	return idx
}

// matchProvince returns the province code for the hint, or "" when it is not recognized.
func (idx *regionIndex) matchProvince(raw string) string {
	name := domain.Normalize(domain.LevelProvince, raw)
	if canonical, ok := domain.ResolveProvinceAlias(name); ok {
		name = canonical
	}
	return idx.provincesByName[name]
}

// matchRegencies returns the set of regency codes the hint names (Bekasi can be both the
// kabupaten and the kota), restricted to provinceCode when known. A kind taken from the
// text ("Kota …", "… City") narrows further when that leaves any match.
func (idx *regionIndex) matchRegencies(raw, provinceCode string) map[string]bool {
	name := domain.Normalize(domain.LevelRegency, raw)
	if name == "" {
		return nil
	}
	kind := regencyKindFromPrefix(raw)
	if base, k, ok := domain.ResolveRegencyAlias(name); ok {
		name, kind = base, k
	}
	var inProvince []*domain.Region
	for _, r := range idx.regenciesByName[name] {
		if provinceCode == "" || r.ParentCode == provinceCode {
			inProvince = append(inProvince, r)
		}
	}
	matches := map[string]bool{}
	for _, r := range inProvince {
		if kind == "" || r.RegencyKind == kind {
			matches[r.Code] = true
		}
	}
	if len(matches) == 0 {
		for _, r := range inProvince {
			matches[r.Code] = true
		}
	}
	return matches
}

func regencyKindFromPrefix(raw string) string {
	plain := domain.Normalize("", raw)
	switch {
	case strings.HasPrefix(plain, "kota "):
		return domain.RegencyKindKota
	case strings.HasPrefix(plain, "kabupaten "), strings.HasPrefix(plain, "kab "):
		return domain.RegencyKindKabupaten
	default:
		return ""
	}
}

func (idx *regionIndex) withAncestors(d *domain.Region) RegionWithAncestors {
	out := RegionWithAncestors{Region: *d}
	if regency, ok := idx.byCode[d.ParentCode]; ok {
		out.RegencyName = regency.Name
		if province, ok := idx.byCode[regency.ParentCode]; ok {
			out.ProvinceName = province.Name
		}
	}
	return out
}
