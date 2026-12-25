// Package mailsender menyimpan transport SMTP dan pengirim email per kategori
// untuk email sistem platform.
package mailsender

import (
	"errors"
	"time"
)

var (
	ErrNotFound        = errors.New("mail sender: not found")
	ErrTransportExists = errors.New("mail sender: transport already exists")
)

type Category string

const (
	CategoryAccount Category = "account"
	CategoryBilling Category = "billing"
	CategorySupport Category = "support"
	CategoryInfo    Category = "info"
)

func AllCategories() []Category {
	return []Category{CategoryAccount, CategoryBilling, CategorySupport, CategoryInfo}
}

func (c Category) Valid() bool {
	for _, v := range AllCategories() {
		if c == v {
			return true
		}
	}
	return false
}

type Transport struct {
	ID                string
	Name              string
	Host              string
	Port              int
	Security          string
	Username          string
	PasswordEncrypted string
	IsActive          bool
	LastTestAt        *time.Time
	LastTestStatus    string
	LastTestError     string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

func (t Transport) HasPassword() bool { return t.PasswordEncrypted != "" }

type Sender struct {
	ID           string
	Category     Category
	FromEmail    string
	FromName     string
	ReplyToEmail string
	ReplyToName  string
	TransportID  string
	IsActive     bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// AuditContext membawa identitas pelaku untuk audit_logs.
type AuditContext struct {
	ActorUserID string
	IPAddress   string
	UserAgent   string
}
