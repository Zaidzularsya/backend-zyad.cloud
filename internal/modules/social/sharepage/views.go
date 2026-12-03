package sharepage

// Meta is the head metadata shared by every page.
type Meta struct {
	Title, Description, CanonicalURL, ImageURL, OGType string
	NoIndex                                            bool
}

// CTA holds the absolute action URLs. HomeURL is the logo link (canonical
// origin). AndroidURL/IOSURL may be empty.
type CTA struct{ HomeURL, RegisterURL, LoginURL, AndroidURL, IOSURL string }

// Card is one "Lagi ramai" or recent-post card.
type Card struct{ URL, ThumbURL, AuthorName, Excerpt string }

type Photo struct {
	URL           string
	Width, Height int
}

type PostBlock struct {
	AuthorName, AuthorUsername, AuthorAvatarURL, AuthorURL string
	PageBadge                                              bool
	Body                                                   string
	Photos                                                 []Photo
	LikeCount, CommentCount                                int
	PublishedAt                                            string // preformatted by the caller (WIB)
}

type PostPage struct {
	Meta     Meta
	CTA      CTA
	Post     PostBlock
	Trending []Card
}

type ProfilePage struct {
	Meta                                   Meta
	CTA                                    CTA
	Name, Username, AvatarURL, Bio, Region string
	FollowerCount, PostCount               int
	Posts                                  []Card
}

type TenantPage struct {
	Meta                      Meta
	CTA                       CTA
	Name, LogoURL, LandingURL string
	Areas                     []string
	FollowerCount             int
	Posts                     []Card
}

type ReferralPage struct {
	Meta     Meta
	CTA      CTA
	Trending []Card
}

type NotFoundPage struct {
	Meta     Meta
	CTA      CTA
	Trending []Card
}
