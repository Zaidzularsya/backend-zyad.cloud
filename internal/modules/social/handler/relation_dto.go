package handler

import "zyad.cloud/internal/modules/social/service"

type followResponse struct {
	Following     bool `json:"following"`
	FollowerCount int  `json:"follower_count"`
}

type userSummaryResponse struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Username     *string `json:"username"`
	AvatarURL    *string `json:"avatar_url"`
	FollowedByMe bool    `json:"followed_by_me"`
}

type userPageResponse struct {
	Items      []userSummaryResponse `json:"items"`
	NextCursor *string               `json:"next_cursor"`
}

func toUserPageResponse(page service.UserPage) userPageResponse {
	items := make([]userSummaryResponse, 0, len(page.Items))
	for _, u := range page.Items {
		items = append(items, userSummaryResponse{ID: u.ID, Name: u.Name, Username: u.Username, AvatarURL: u.AvatarURL, FollowedByMe: u.FollowedByMe})
	}
	out := userPageResponse{Items: items}
	if page.NextCursor != "" {
		next := page.NextCursor
		out.NextCursor = &next
	}
	return out
}

type regionNameResponse struct {
	Code         string `json:"code"`
	DistrictName string `json:"district_name"`
	RegencyName  string `json:"regency_name"`
}

// profileResponse deliberately has no email, phone, tenant or billing field.
type profileResponse struct {
	ID             string              `json:"id"`
	Name           string              `json:"name"`
	Username       *string             `json:"username"`
	AvatarURL      *string             `json:"avatar_url"`
	Bio            *string             `json:"bio"`
	Region         *regionNameResponse `json:"region"`
	FollowerCount  int                 `json:"follower_count"`
	FollowingCount int                 `json:"following_count"`
	PostCount      int                 `json:"post_count"`
	FollowedByMe   bool                `json:"followed_by_me"`
	FollowsMe      bool                `json:"follows_me"`
	IsMe           bool                `json:"is_me"`
	MutedByMe      bool                `json:"muted_by_me"`
}

func toProfileResponse(p service.ProfileDTO) profileResponse {
	out := profileResponse{
		ID: p.ID, Name: p.Name, Username: p.Username, AvatarURL: p.AvatarURL, Bio: p.Bio,
		FollowerCount: p.FollowerCount, FollowingCount: p.FollowingCount, PostCount: p.PostCount,
		FollowedByMe: p.FollowedByMe, FollowsMe: p.FollowsMe, IsMe: p.IsMe, MutedByMe: p.MutedByMe,
	}
	if p.Region != nil {
		out.Region = &regionNameResponse{Code: p.Region.Code, DistrictName: p.Region.DistrictName, RegencyName: p.Region.RegencyName}
	}
	return out
}

// publicPageResponse deliberately has no email, phone, member or billing field.
type publicPageResponse struct {
	OrganizationID string               `json:"organization_id"`
	Name           string               `json:"name"`
	LogoURL        *string              `json:"logo_url"`
	ServiceAreas   []regionNameResponse `json:"service_areas"`
	FollowerCount  int                  `json:"follower_count"`
	PostCount      int                  `json:"post_count"`
	FollowedByMe   bool                 `json:"followed_by_me"`
	LandingURL     *string              `json:"landing_url"`
}

func toPublicPageResponse(p service.PublicPageDTO) publicPageResponse {
	areas := make([]regionNameResponse, 0, len(p.ServiceAreas))
	for _, a := range p.ServiceAreas {
		areas = append(areas, regionNameResponse{Code: a.Code, DistrictName: a.DistrictName, RegencyName: a.RegencyName})
	}
	return publicPageResponse{
		OrganizationID: p.OrganizationID, Name: p.Name, LogoURL: p.LogoURL, ServiceAreas: areas,
		FollowerCount: p.FollowerCount, PostCount: p.PostCount, FollowedByMe: p.FollowedByMe, LandingURL: p.LandingURL,
	}
}
