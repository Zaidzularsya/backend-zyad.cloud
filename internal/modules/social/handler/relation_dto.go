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
