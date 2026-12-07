package handler

import "zyad.cloud/internal/modules/messaging/service"

type startConversationRequest struct {
	UserID string `json:"user_id"`
}

type sendMessageRequest struct {
	ClientID string  `json:"client_id"`
	Body     string  `json:"body"`
	MediaID  *string `json:"media_id"`
}

type markReadRequest struct {
	MessageID string `json:"message_id"`
}

type conversationPageResponse struct {
	Items      []service.ConversationDTO `json:"items"`
	NextCursor *string                   `json:"next_cursor"`
}

type messagePageResponse struct {
	Items      []service.MessageDTO `json:"items"`
	NextCursor *string              `json:"next_cursor"`
}

type countResponse struct {
	Count int `json:"count"`
}

type unreadCountResponse struct {
	UnreadCount int `json:"unread_count"`
}
