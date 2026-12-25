package template

import (
	"testing"

	"zyad.cloud/internal/core/notification/domain"
)

// Templates below mirror the seed migrations (subject/body/available_variables)
// so that a drift between the registry and the seeds is caught by Renderer.
func TestRendererRendersSeededB0Templates(t *testing.T) {
	v := func(key string, required bool) domain.NotificationVariable {
		return domain.NotificationVariable{Key: key, Required: required}
	}
	cases := []struct {
		name     string
		tpl      domain.NotificationTemplate
		payload  map[string]any
		wantSubj string
	}{
		{
			name: "auth.email_verification (000012)",
			tpl: domain.NotificationTemplate{
				Code: "auth.email_verification", Channel: domain.ChannelEmail, Locale: "id-ID",
				SubjectTemplate:    "Verifikasi email Anda untuk {{app_name}}",
				BodyTemplate:       "Hi {{user_name}}, silakan verifikasi alamat email Anda untuk {{app_name}} dengan mengeklik link berikut: {{verification_url}}. Link ini berlaku sampai {{expired_at}}.",
				AvailableVariables: []domain.NotificationVariable{v("app_name", true), v("user_name", true), v("verification_url", true), v("expired_at", true)},
			},
			payload:  map[string]any{"app_name": "Zyad Cloud", "user_name": "Admin", "verification_url": "https://x.test/v?t=1", "expired_at": "2026-06-12 10:00 WIB"},
			wantSubj: "Verifikasi email Anda untuk Zyad Cloud",
		},
		{
			name: "crm.sales_order_created (000147)",
			tpl: domain.NotificationTemplate{
				Code: "crm.sales_order_created", Channel: domain.ChannelEmail, Locale: "id-ID",
				SubjectTemplate:    "SO {{so_number}} siap dikonfirmasi",
				BodyTemplate:       "Hi {{user_name}}, penawaran {{quotation_number}} disetujui. Lengkapi tanggal mulai dan data penagihan lalu konfirmasi: {{so_url}}",
				AvailableVariables: []domain.NotificationVariable{v("app_name", true), v("user_name", true), v("so_number", true), v("quotation_number", true), v("so_url", true)},
			},
			payload:  map[string]any{"app_name": "Zyad Cloud", "user_name": "Sari", "so_number": "SO-1", "quotation_number": "QUO-1", "so_url": "https://x.test/so/1"},
			wantSubj: "SO SO-1 siap dikonfirmasi",
		},
		{
			name: "social.moderation_post_hidden (000199)",
			tpl: domain.NotificationTemplate{
				Code: "social.moderation_post_hidden", Channel: domain.ChannelEmail, Locale: "id-ID",
				SubjectTemplate:    "Postingan disembunyikan otomatis setelah {{report_count}} laporan",
				BodyTemplate:       "Sebuah postingan di {{app_name}} disembunyikan otomatis setelah menerima {{report_count}} laporan: \"{{post_excerpt}}\". Mohon tinjau dan putuskan untuk memulihkan atau menghapusnya: {{review_url}}",
				AvailableVariables: []domain.NotificationVariable{v("app_name", true), v("post_excerpt", true), v("report_count", true), v("review_url", true)},
			},
			payload:  map[string]any{"app_name": "Zyad Cloud", "post_excerpt": "Promo", "report_count": "3", "review_url": "https://x.test/m"},
			wantSubj: "Postingan disembunyikan otomatis setelah 3 laporan",
		},
		{
			name: "social.media_storage_warning (000199)",
			tpl: domain.NotificationTemplate{
				Code: "social.media_storage_warning", Channel: domain.ChannelEmail, Locale: "id-ID",
				SubjectTemplate:    "Penyimpanan media sosial mencapai {{percent}}%",
				BodyTemplate:       "Penyimpanan media sosial {{app_name}} sudah terpakai {{percent}}% dari batas {{cap_bytes}} byte. Rincian: media aktif {{active_bytes}} byte, karantina {{quarantine_bytes}} byte, total {{total_bytes}} byte.",
				AvailableVariables: []domain.NotificationVariable{v("app_name", true), v("percent", true), v("active_bytes", true), v("quarantine_bytes", true), v("total_bytes", true), v("cap_bytes", true)},
			},
			payload:  map[string]any{"app_name": "Zyad Cloud", "percent": "80", "active_bytes": "7", "quarantine_bytes": "1", "total_bytes": "8", "cap_bytes": "10"},
			wantSubj: "Penyimpanan media sosial mencapai 80%",
		},
	}
	r := NewRenderer(nil)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := r.Render(tc.tpl, tc.payload)
			if err != nil {
				t.Fatalf("Render() error = %v", err)
			}
			if got.Subject != tc.wantSubj {
				t.Fatalf("Subject = %q, want %q", got.Subject, tc.wantSubj)
			}
		})
	}
}

func TestRendererRendersSeededWelcomeTemplate(t *testing.T) {
	v := func(key string) domain.NotificationVariable {
		return domain.NotificationVariable{Key: key, Required: true}
	}
	tpl := domain.NotificationTemplate{
		Code: "auth.welcome", Channel: domain.ChannelEmail, Locale: "id-ID",
		SubjectTemplate:    "Selamat datang di {{app_name}}",
		BodyTemplate:       "Hi {{user_name}}, akun {{app_name}} Anda sudah aktif.\n\nLangkah berikutnya: buat workspace untuk bisnis Anda, lalu tambahkan kontak pertama atau terbitkan halaman landing. Mulai dari dasbor: {{dashboard_url}}\n\nButuh bantuan? Balas email ini, tim kami akan menjawab.",
		AvailableVariables: []domain.NotificationVariable{v("app_name"), v("user_name"), v("dashboard_url")},
	}
	got, err := NewRenderer(nil).Render(tpl, map[string]any{"app_name": "Zyad Cloud", "user_name": "Sari", "dashboard_url": "https://app.example.test/app"})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if got.Subject != "Selamat datang di Zyad Cloud" {
		t.Fatalf("Subject = %q", got.Subject)
	}
	if got.Action == nil || got.Action.Label != "Buka Zyad Cloud" || got.Action.URL != "https://app.example.test/app" {
		t.Fatalf("Action = %+v", got.Action)
	}
}
