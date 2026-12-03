package sharepage

import "strings"

var crawlerTokens = []string{
	"whatsapp", "facebookexternalhit", "facebot", "twitterbot", "telegrambot",
	"slackbot", "linkedinbot", "discordbot", "googlebot", "bingbot", "applebot",
}

// IsCrawler reports whether the user agent is a link-preview or search bot.
// An empty user agent is treated as a crawler so visits are not inflated.
func IsCrawler(userAgent string) bool {
	ua := strings.ToLower(strings.TrimSpace(userAgent))
	if ua == "" {
		return true
	}
	for _, t := range crawlerTokens {
		if strings.Contains(ua, t) {
			return true
		}
	}
	return false
}
