package mailsender

import "time"

// TransportRequest dipakai untuk membuat dan mengubah transport SMTP.
// IsActive nil: default true saat dibuat, tidak berubah saat diubah.
// Password kosong saat diubah berarti password lama dipertahankan.
type TransportRequest struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
	Username string `json:"username"`
	Password string `json:"password"`
	IsActive *bool  `json:"is_active"`
}

// TransportResponse sengaja tidak memuat password maupun ciphertext-nya.
type TransportResponse struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Host           string     `json:"host"`
	Port           int        `json:"port"`
	Security       string     `json:"security"`
	Username       string     `json:"username"`
	HasPassword    bool       `json:"has_password"`
	IsActive       bool       `json:"is_active"`
	LastTestAt     *time.Time `json:"last_test_at"`
	LastTestStatus string     `json:"last_test_status"`
	LastTestError  string     `json:"last_test_error"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type SenderRequest struct {
	FromEmail    string `json:"from_email"`
	FromName     string `json:"from_name"`
	ReplyToEmail string `json:"reply_to_email"`
	ReplyToName  string `json:"reply_to_name"`
	IsActive     *bool  `json:"is_active"`
}

type SenderResponse struct {
	Category     string    `json:"category"`
	FromEmail    string    `json:"from_email"`
	FromName     string    `json:"from_name"`
	ReplyToEmail string    `json:"reply_to_email"`
	ReplyToName  string    `json:"reply_to_name"`
	TransportID  string    `json:"transport_id"`
	IsActive     bool      `json:"is_active"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type CategorySenderItem struct {
	Category        string          `json:"category"`
	Label           string          `json:"label"`
	Sender          *SenderResponse `json:"sender"`
	TemplateCount   int             `json:"template_count"`
	EffectiveSource string          `json:"effective_source"`
}

type TestRequest struct {
	To        string `json:"to"`
	FromEmail string `json:"from_email"`
}

type TestResult struct {
	Status    string `json:"status"`
	MessageID string `json:"message_id,omitempty"`
	Error     string `json:"error,omitempty"`
}

const (
	TestStatusOK     = "ok"
	TestStatusFailed = "failed"
)

type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}
