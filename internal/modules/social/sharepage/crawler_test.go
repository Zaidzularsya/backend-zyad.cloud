package sharepage

import "testing"

func TestIsCrawler(t *testing.T) {
	yes := []string{"WhatsApp/2.23", "facebookexternalhit/1.1", "", "Twitterbot/1.0", "Mozilla/5.0 (compatible; Googlebot/2.1)", "TelegramBot (like TwitterBot)", "Slackbot-LinkExpanding 1.0", "LinkedInBot/1.0", "Discordbot/2.0", "Mozilla/5.0 (compatible; bingbot/2.0)", "Facebot", "Applebot/0.1", "whatsapp/2"}
	for _, ua := range yes {
		if !IsCrawler(ua) {
			t.Errorf("expected crawler: %q", ua)
		}
	}
	no := "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36"
	if IsCrawler(no) {
		t.Error("Chrome Android must not be crawler")
	}
}
