package main

// Unofficial client for the Mariana Tek customer API that powers barrys.com
// booking. Discovered endpoints:
//
//   GET  {tenant}/api/customer/v1/classes?min_start_date=&max_start_date=&location=a,b|region=&page_size=
//   GET  {tenant}/api/customer/v1/locations?page_size=
//   GET  {tenant}/o/authorize/   (OAuth2 authorization-code + PKCE; redirects to hosted Django login)
//   POST {tenant}/auth/login/    (Django form: csrfmiddlewaretoken, username, password)
//   POST {tenant}/o/token/       (code exchange and refresh_token grant; password grant is disabled)
//
// The schedule endpoints are public; a Bearer token only adds the personal
// is_user_reserved / is_user_waitlisted flags to each class.

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	defaultTenant   = "https://barrysbootcamp.marianatek.com"
	defaultClientID = "sbLziNCoF5HcOhkSV6zRL8O7betwd3mDDIQbWZa3" // public client id embedded in the barrys.com booking widget
	userAgent       = "barrys-cli/1.0 (unofficial personal schedule viewer)"
	oauthScope      = "read:account"
)

type Client struct {
	Tenant      string
	ClientID    string
	RedirectURI string
	HTTP        *http.Client
	Token       string
	Verbose     bool
}

func NewClient(tenant, clientID string) *Client {
	tenant = strings.TrimRight(tenant, "/")
	// The registered OAuth redirect URI lives on the matching marianaiframes.com host.
	redirect := ""
	if u, err := url.Parse(tenant); err == nil {
		host := strings.Replace(u.Host, ".marianatek.com", ".marianaiframes.com", 1)
		redirect = "https://" + host + "/iframe/callback/"
	}
	return &Client{
		Tenant:      tenant,
		ClientID:    clientID,
		RedirectURI: redirect,
		HTTP:        &http.Client{Timeout: 45 * time.Second},
	}
}

func (c *Client) debugf(format string, args ...any) {
	if c.Verbose {
		fmt.Fprintf(os.Stderr, "[barrys] "+format+"\n", args...)
	}
}

// ---------- token cache ----------

type cachedToken struct {
	Email        string    `json:"email"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
}

func tokenCachePath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "barrys", "token.json")
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

// httpStatusError is a non-success HTTP response, kept as a type so callers
// (the probe's failure classifier) can tell a 404 from a 503 without parsing
// error strings.
type httpStatusError struct {
	Op     string // request description, e.g. "GET https://…" or "token endpoint"
	Status int
	Detail string // flattened response body; may be empty
}

func (e *httpStatusError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("%s: HTTP %d", e.Op, e.Status)
	}
	return fmt.Sprintf("%s: HTTP %d: %s", e.Op, e.Status, e.Detail)
}

// EnsureAuth makes c.Token valid, preferring the cached token, then the
// refresh grant, then a full headless login with the email and password in
// src. With nothing configured it can still succeed off the cache; otherwise
// it reports that a login is needed.
func (c *Client) EnsureAuth(src *loginSource) error {
	email := src.cacheEmail()
	if p := tokenCachePath(); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			var ct cachedToken
			if json.Unmarshal(b, &ct) == nil && (email == "" || ct.Email == email) {
				email = ct.Email
				if time.Until(ct.ExpiresAt) > time.Minute {
					c.Token = ct.AccessToken
					c.debugf("using cached token (expires %s)", ct.ExpiresAt.Local().Format(time.RFC3339))
					return nil
				}
				if ct.RefreshToken != "" {
					tr, err := c.tokenRequest(url.Values{
						"grant_type":    {"refresh_token"},
						"refresh_token": {ct.RefreshToken},
						"client_id":     {c.ClientID},
					})
					if err == nil {
						c.debugf("refreshed expired token")
						c.saveToken(email, tr)
						return nil
					}
					c.debugf("refresh failed (%v); doing full login", err)
				}
			}
		}
	}
	email, password, err := src.read()
	if err != nil {
		return err
	}
	tr, err := c.login(email, password)
	if err != nil {
		return err
	}
	c.debugf("logged in as %s", email)
	c.saveToken(email, tr)
	return nil
}

func (c *Client) saveToken(email string, tr *tokenResponse) {
	c.Token = tr.AccessToken
	p := tokenCachePath()
	if p == "" {
		return
	}
	ct := cachedToken{
		Email:        email,
		AccessToken:  tr.AccessToken,
		RefreshToken: tr.RefreshToken,
		ExpiresAt:    time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second),
	}
	b, _ := json.MarshalIndent(ct, "", "  ")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		c.debugf("could not write token cache: %v", err)
	}
}

// ---------- headless OAuth login ----------

var (
	csrfRe  = regexp.MustCompile(`name="csrfmiddlewaretoken" value="([^"]+)"`)
	errLiRe = regexp.MustCompile(`(?s)<ul class="errorlist[^"]*">.*?<li>\s*(.*?)\s*</li>`)
	tagRe   = regexp.MustCompile(`<[^>]+>`)
)

// loginRejectedError is the hosted login form refusing the email and
// password, as opposed to a flow that broke on the way.
type loginRejectedError struct{ msg string }

func (e *loginRejectedError) Error() string { return "login failed: " + e.msg }

// login drives the widget's authorization-code + PKCE flow end to end:
// /o/authorize/ -> hosted Django login form -> /o/authorize/ -> callback
// with ?code= -> /o/token/ exchange.
func (c *Client) login(email, password string) (*tokenResponse, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{
		Jar:     jar,
		Timeout: 45 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse // handle every redirect manually
		},
	}

	verifier := randURLSafe(48)
	sum := sha256.Sum256([]byte(verifier))
	state := randHex(16)
	q := url.Values{
		"client_id":             {c.ClientID},
		"redirect_uri":          {c.RedirectURI},
		"response_type":         {"code"},
		"response_mode":         {"query"},
		"scope":                 {oauthScope},
		"state":                 {state},
		"nonce":                 {randHex(16)},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	authURL := c.Tenant + "/o/authorize/?" + q.Encode()

	// Step 1: authorize redirects an anonymous session to the login page.
	loc, _, err := c.step(hc, "GET", authURL, nil, "")
	if err != nil {
		return nil, fmt.Errorf("authorize: %w", err)
	}
	if !strings.HasPrefix(loc, c.RedirectURI) {
		loginURL := loc
		if loginURL == "" {
			return nil, fmt.Errorf("authorize did not redirect to a login page")
		}

		// Step 2: fetch the login form for its CSRF token.
		_, body, err := c.step(hc, "GET", loginURL, nil, "")
		if err != nil {
			return nil, fmt.Errorf("login page: %w", err)
		}
		m := csrfRe.FindStringSubmatch(body)
		if m == nil {
			return nil, fmt.Errorf("no CSRF token on login page %s", loginURL)
		}

		// Step 3: submit credentials.
		form := url.Values{
			"csrfmiddlewaretoken": {m[1]},
			"username":            {email},
			"password":            {password},
		}
		loc, body, err = c.step(hc, "POST", loginURL, form, loginURL)
		if err != nil {
			return nil, fmt.Errorf("login submit: %w", err)
		}
		if loc == "" {
			msg := "credentials rejected"
			if em := errLiRe.FindStringSubmatch(body); em != nil {
				msg = html.UnescapeString(strings.TrimSpace(tagRe.ReplaceAllString(em[1], "")))
			}
			return nil, &loginRejectedError{msg}
		}

		// Step 4: follow redirects back through /o/authorize/ to the callback.
		for hops := 0; !strings.HasPrefix(loc, c.RedirectURI); hops++ {
			if hops >= 5 {
				return nil, fmt.Errorf("login flow did not reach callback (stuck at %s)", loc)
			}
			next, _, err := c.step(hc, "GET", loc, nil, "")
			if err != nil {
				return nil, err
			}
			if next == "" {
				return nil, fmt.Errorf("expected redirect from %s", loc)
			}
			loc = next
		}
	}

	cb, err := url.Parse(loc)
	if err != nil {
		return nil, err
	}
	if s := cb.Query().Get("state"); s != state {
		return nil, fmt.Errorf("OAuth state mismatch")
	}
	code := cb.Query().Get("code")
	if code == "" {
		return nil, fmt.Errorf("no authorization code in callback %s", loc)
	}

	// Step 5: exchange the code.
	return c.tokenRequest(url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {c.RedirectURI},
		"client_id":     {c.ClientID},
		"code_verifier": {verifier},
	})
}

// step performs one request without following redirects and returns the
// resolved Location (empty if none) plus the response body.
func (c *Client) step(hc *http.Client, method, u string, form url.Values, referer string) (string, string, error) {
	var rd io.Reader
	if form != nil {
		rd = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, u, rd)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", userAgent)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	c.debugf("%s %s -> %d", method, u, resp.StatusCode)
	if resp.StatusCode >= 400 {
		return "", "", &httpStatusError{Op: method + " " + u, Status: resp.StatusCode}
	}
	loc := resp.Header.Get("Location")
	if loc != "" {
		if abs, err := resp.Request.URL.Parse(loc); err == nil {
			loc = abs.String()
		}
	}
	return loc, string(body), nil
}

func (c *Client) tokenRequest(form url.Values) (*tokenResponse, error) {
	req, err := http.NewRequest("POST", c.Tenant+"/o/token/", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		return nil, &httpStatusError{Op: "token endpoint", Status: resp.StatusCode, Detail: snippet(body)}
	}
	var tr tokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return nil, fmt.Errorf("token endpoint: %w", err)
	}
	return &tr, nil
}

// ---------- schedule API ----------

// SpotOptions quirk: on the classes *list* endpoint, primary_capacity and
// secondary_capacity come back summed across every class in the response
// (the per-class values are only on /classes/{id}); the four availability
// numbers plus the standby/waitlist capacities are genuinely per-class.
type SpotOptions struct {
	PrimaryAvailability   int `json:"primary_availability"`
	PrimaryCapacity       int `json:"primary_capacity"`
	SecondaryAvailability int `json:"secondary_availability"`
	SecondaryCapacity     int `json:"secondary_capacity"`
	StandbyAvailability   int `json:"standby_availability"`
	StandbyCapacity       int `json:"standby_capacity"`
	WaitlistAvailability  int `json:"waitlist_availability"`
	WaitlistCapacity      int `json:"waitlist_capacity"`
}

type Region struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Location struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	City          string `json:"city"`
	StateProvince string `json:"state_province"`
	Timezone      string `json:"timezone"`
	Listed        bool   `json:"listed"`
	Region        Region `json:"region"`
}

type Class struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	AvailableSpotCount int    `json:"available_spot_count"`
	Capacity           int    `json:"capacity"`
	BookingStart       string `json:"booking_start_datetime"`
	ClassType          struct {
		Name     string `json:"name"`
		Duration int    `json:"duration"`
	} `json:"class_type"`
	ClassroomName string `json:"classroom_name"`
	Instructors   []struct {
		Name string `json:"name"`
	} `json:"instructors"`
	IsCancelled      bool `json:"is_cancelled"`
	IsUserReserved   bool `json:"is_user_reserved"`
	IsUserWaitlisted bool `json:"is_user_waitlisted"`
	// IsUserGuestReserved: the account holds a reservation in this class made
	// for a guest (not for itself); is_user_reserved stays false then.
	IsUserGuestReserved bool        `json:"is_user_guest_reserved"`
	LayoutFormat        string      `json:"layout_format"`
	Location            Location    `json:"location"`
	SpotOptions         SpotOptions `json:"spot_options"`
	StartDate           string      `json:"start_date"`
	StartTime           string      `json:"start_time"`
	StartDatetime       time.Time   `json:"start_datetime"`
	WaitlistCount       *int        `json:"waitlist_count"`
}

// collectPaged follows pagination across all result pages. The API uses two
// shapes: a top-level "next" URL (schedule endpoints) and JSON:API-style
// "links.next" (the /me/* endpoints).
func collectPaged[T any](c *Client, first string) ([]T, error) {
	var out []T
	next := first
	for page := 0; next != "" && page < 50; page++ {
		var pr struct {
			Next  *string `json:"next"`
			Links struct {
				Next *string `json:"next"`
			} `json:"links"`
			Results []T `json:"results"`
		}
		if err := c.getJSON(next, &pr); err != nil {
			return nil, err
		}
		out = append(out, pr.Results...)
		next = ""
		if pr.Next != nil {
			next = *pr.Next
		} else if pr.Links.Next != nil {
			next = *pr.Links.Next
		}
	}
	return out, nil
}

// Classes fetches every class between minDate and maxDate (inclusive,
// YYYY-MM-DD) for the given location IDs, or for a whole region if region is
// non-empty.
func (c *Client) Classes(minDate, maxDate string, locations []string, region string) ([]Class, error) {
	q := url.Values{
		"min_start_date": {minDate},
		"max_start_date": {maxDate},
		"page_size":      {"100"},
	}
	if region != "" {
		q.Set("region", region)
	} else {
		q.Set("location", strings.Join(locations, ","))
	}
	return collectPaged[Class](c, c.Tenant+"/api/customer/v1/classes?"+q.Encode())
}

func (c *Client) Locations() ([]Location, error) {
	return collectPaged[Location](c, c.Tenant+"/api/customer/v1/locations?page_size=100")
}

func (c *Client) getJSON(u string, out any) error {
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequest("GET", u, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", userAgent)
		if c.Token != "" {
			req.Header.Set("Authorization", "Bearer "+c.Token)
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return err
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		c.debugf("GET %s -> %d (%d bytes)", u, resp.StatusCode, len(body))
		if (resp.StatusCode == 401 || resp.StatusCode == 403) && c.Token != "" && attempt == 0 {
			fmt.Fprintln(os.Stderr, "warning: saved token rejected; retrying without login")
			c.Token = ""
			continue
		}
		if resp.StatusCode != 200 {
			return &httpStatusError{Op: "GET " + u, Status: resp.StatusCode, Detail: snippet(body)}
		}
		return json.Unmarshal(body, out)
	}
}

// ---------- account & booking API ----------

type Spot struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	SpotType struct {
		ID        string `json:"id"`
		IsPrimary bool   `json:"is_primary"`
		Name      string `json:"name"`
	} `json:"spot_type"`
	XPosition   float64 `json:"x_position"`
	YPosition   float64 `json:"y_position"`
	IsAvailable bool    `json:"is_available"` // populated on the class-detail layout
}

// ClassDetail is a Class plus the spot layout; layout (with per-spot
// is_available) is only returned on authenticated requests.
type ClassDetail struct {
	Class
	Layout struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Spots []Spot `json:"spots"`
	} `json:"layout"`
}

func (c *Client) ClassDetail(id string) (*ClassDetail, error) {
	var d ClassDetail
	if err := c.getJSON(c.Tenant+"/api/customer/v1/classes/"+url.PathEscape(id), &d); err != nil {
		return nil, err
	}
	return &d, nil
}

type PaymentOption struct {
	ID           string  `json:"id"`
	Description  string  `json:"description"`
	ErrorCode    *string `json:"error_code"`
	ErrorMessage *string `json:"error_message"`
	// MembershipPayment is the membership behind a membership option, null
	// for a credit. It stays raw because only its booking window is read: a
	// field of another type than expected must not fail the whole list.
	MembershipPayment json.RawMessage `json:"membership_payment"`
}

// MembershipID is the ID of the membership behind the option ("" for a
// credit): option IDs are "membership-<id>".
func (o *PaymentOption) MembershipID() string {
	id, _ := strings.CutPrefix(o.ID, "membership-")
	if id == o.ID {
		return ""
	}
	return id
}

// BookingWindow is the paying membership's own booking rule, such as
// "Reserve from 12:00 PM 7 days in advance", or "" when the option carries
// none.
func (o *PaymentOption) BookingWindow() string {
	var m struct {
		BookingWindow string `json:"booking_window_display"`
	}
	if json.Unmarshal(o.MembershipPayment, &m) != nil {
		return ""
	}
	return m.BookingWindow
}

func (c *Client) PaymentOptions(classID string) ([]PaymentOption, error) {
	var pr struct {
		UserPaymentOptions []PaymentOption `json:"user_payment_options"`
	}
	err := c.getJSON(c.Tenant+"/api/customer/v1/classes/"+url.PathEscape(classID)+"/payment_options", &pr)
	return pr.UserPaymentOptions, err
}

type Reservation struct {
	ID               string `json:"id"`
	ReservationType  string `json:"reservation_type"`
	Status           string `json:"status"`
	IsBookedForMe    *bool  `json:"is_booked_for_me"` // false: booked by the account for a guest
	WaitlistPosition *int   `json:"waitlist_position"`
	Spot             *Spot  `json:"spot"`
	ClassSession     *Class `json:"class_session"`
}

// ForGuest reports whether the account booked this reservation for someone
// else. An absent is_booked_for_me counts as the account's own.
func (r *Reservation) ForGuest() bool {
	return r.IsBookedForMe != nil && !*r.IsBookedForMe
}

func (c *Client) Reservations(upcoming bool) ([]Reservation, error) {
	q := url.Values{"page_size": {"100"}}
	if upcoming {
		q.Set("is_upcoming", "true")
		q.Set("ordering", "class_start_datetime")
	}
	return collectPaged[Reservation](c, c.Tenant+"/api/customer/v1/me/reservations?"+q.Encode())
}

type Credit struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	CreditsRemaining int     `json:"credits_remaining"`
	CreditsTotal     int     `json:"credits_total"`
	CreditsUsed      int     `json:"credits_used"`
	Expiration       *string `json:"expiration_datetime"`
	IsExpired        bool    `json:"is_expired"`
	IsValidForGuests bool    `json:"is_valid_for_guests"`
	ProductID        *string `json:"product_id"`
}

func (c *Client) Credits() ([]Credit, error) {
	return collectPaged[Credit](c, c.Tenant+"/api/customer/v1/me/credits?page_size=100")
}

type ProductListing struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Description       string  `json:"description"`
	Banner            string  `json:"banner"`
	Price             float64 `json:"price"`
	PriceInclTax      float64 `json:"price_incl_tax"`
	CurrencyCode      string  `json:"currency_code"`
	ProductType       string  `json:"product_type"`
	IsInStock         bool    `json:"is_in_stock"`
	ShouldDisplayIncl bool    `json:"should_display_price_include_tax"`
	DisplayAttributes []struct {
		Name  string  `json:"name"`
		Value *string `json:"value"`
	} `json:"product_display_attributes"`
}

// Attr returns a product_display_attributes value by name ("" when absent).
func (p *ProductListing) Attr(name string) string {
	for _, a := range p.DisplayAttributes {
		if a.Name == name && a.Value != nil {
			return *a.Value
		}
	}
	return ""
}

// DisplayPrice is the price the buy page shows (tax-inclusive when the
// tenant is configured that way).
func (p *ProductListing) DisplayPrice() float64 {
	if p.ShouldDisplayIncl {
		return p.PriceInclTax
	}
	return p.Price
}

type BuyPageSection struct {
	Name            string           `json:"name"`
	ProductListings []ProductListing `json:"product_listings"`
}

// BuyPage fetches the purchase offerings shown on /buy/{locationId}
// (class packages, memberships, gift cards, promos...).
func (c *Client) BuyPage(locationID string) ([]BuyPageSection, error) {
	var d struct {
		Name     string           `json:"name"`
		Sections []BuyPageSection `json:"buy_page_sections"`
	}
	err := c.getJSON(c.Tenant+"/api/customer/v1/locations/"+url.PathEscape(locationID)+"/buy-page", &d)
	return d.Sections, err
}

type Membership struct {
	ID                       string `json:"id"`
	Name                     string `json:"name"`
	IsActive                 bool   `json:"is_active"`
	Status                   string `json:"status"`
	CustomerUsageLimit       *int   `json:"customer_usage_limit"` // null = unlimited
	RemainingUsageCount      *int   `json:"remaining_usage_count"`
	GuestUsageLimit          *int   `json:"guest_usage_limit"`
	GuestRemainingUsageCount *int   `json:"guest_remaining_usage_count"`
	StartDate                string `json:"start_date"`
	EndDate                  string `json:"end_date"`
	NextChargeDate           string `json:"next_charge_date"`
	BookingWindow            string `json:"booking_window_display"`
}

func (c *Client) Memberships() ([]Membership, error) {
	return collectPaged[Membership](c, c.Tenant+"/api/customer/v1/me/memberships?page_size=100")
}

// PastReservations returns the full reservation history, newest first.
func (c *Client) PastReservations() ([]Reservation, error) {
	q := url.Values{
		"page_size":   {"100"},
		"is_upcoming": {"false"},
		"ordering":    {"-class_start_datetime"},
	}
	return collectPaged[Reservation](c, c.Tenant+"/api/customer/v1/me/reservations?"+q.Encode())
}

func (c *Client) Reservation(id string) (*Reservation, error) {
	var r Reservation
	err := c.getJSON(c.Tenant+"/api/customer/v1/me/reservations/"+url.PathEscape(id), &r)
	return &r, err
}

// CreateReservation books a class. spotID may be empty (locations without
// pick-a-spot, or standby/waitlist reservations); resType is "standard",
// "standby" or "waitlist".
func (c *Client) CreateReservation(classID, spotID, resType, paymentOptionID string) (*Reservation, error) {
	body := map[string]any{
		"class_session":    map[string]string{"id": classID},
		"is_booked_for_me": true,
		"reservation_type": resType,
		"payment_option":   map[string]string{"id": paymentOptionID},
	}
	if spotID != "" {
		body["spot"] = map[string]string{"id": spotID}
	}
	var r Reservation
	if err := c.postJSON("/me/reservations", body, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

type CancelPenalty struct {
	IsPenaltyCancel bool   `json:"is_penalty_cancel"`
	Message         string `json:"message"`
}

// noPenaltyMessage is how Barry's says a cancel is free. It is anchored to the
// whole message on purpose: one that takes a usage or charges a fee can share
// most of these words ("you will not lose a usage and you will be charged…").
var noPenaltyMessage = regexp.MustCompile(`(?i)^by cancell?ing, you will not lose a (usage|credit) and you will not be charged a fee\.?$`)

// Costs reports whether cancelling loses a usage/credit or incurs a fee.
// is_penalty_cancel alone does not say: since at least 2026-11-29 the API also
// sets it on free cancels days before class, where only the message is right.
// A flagged cancel with any other message, or none, counts as costing.
func (p *CancelPenalty) Costs() bool {
	return p.IsPenaltyCancel && !noPenaltyMessage.MatchString(strings.TrimSpace(p.Message))
}

// Policy is the API's message, or a stand-in when it sent none.
func (p *CancelPenalty) Policy() string {
	switch {
	case p.Message != "":
		return p.Message
	case p.IsPenaltyCancel:
		return "Barry's flags a penalty without saying what it is"
	default:
		return "no penalty (early cancel)"
	}
}

func (c *Client) CancelPenalty(reservationID string) (*CancelPenalty, error) {
	var p CancelPenalty
	err := c.getJSON(c.Tenant+"/api/customer/v1/me/reservations/"+url.PathEscape(reservationID)+"/cancel_penalty", &p)
	return &p, err
}

func (c *Client) CancelReservation(reservationID string) (*Reservation, error) {
	var r Reservation
	if err := c.postJSON("/me/reservations/"+url.PathEscape(reservationID)+"/cancel", nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// SwapSpot moves an existing reservation to a different spot in the same
// class (the customer API's swap_spots action) and returns the updated
// reservation. The API refuses with a validation error when the destination
// spot is held or taken, leaving the reservation on its current spot.
// The body is the flat {"spot": "<id>"} of the published customer-API docs —
// the endpoint's own OPTIONS docstring shows {"data": {"spot": ...}}, but
// the live tenant 422s on that shape.
func (c *Client) SwapSpot(reservationID, spotID string) (*Reservation, error) {
	var r Reservation
	if err := c.postJSON("/me/reservations/"+url.PathEscape(reservationID)+"/swap_spots", map[string]string{"spot": spotID}, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func (c *Client) postJSON(path string, body, out any) error {
	if c.Token == "" {
		return fmt.Errorf("not logged in")
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest("POST", c.Tenant+"/api/customer/v1"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	c.debugf("POST %s -> %d (%d bytes)", path, resp.StatusCode, len(rb))
	if resp.StatusCode >= 300 {
		return &httpStatusError{Op: "POST " + path, Status: resp.StatusCode, Detail: apiErrorMessage(rb)}
	}
	if out != nil && len(rb) > 0 {
		return json.Unmarshal(rb, out)
	}
	return nil
}

// apiErrorMessage flattens DRF-style error bodies such as
// {"reservation_type":["This field is required."]} or
// {"non_field_errors":["..."]} or {"detail":"..."} into one line.
func apiErrorMessage(body []byte) string {
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return snippet(body)
	}
	var parts []string
	for field, v := range m {
		var msgs []string
		switch vv := v.(type) {
		case string:
			msgs = []string{vv}
		case []any:
			for _, e := range vv {
				if s, ok := e.(string); ok {
					msgs = append(msgs, s)
				}
			}
		}
		if len(msgs) == 0 {
			continue
		}
		label := field + ": "
		if field == "non_field_errors" || field == "detail" {
			label = ""
		}
		parts = append(parts, label+strings.Join(msgs, "; "))
	}
	if len(parts) == 0 {
		return snippet(body)
	}
	sort.Strings(parts)
	return strings.Join(parts, " · ")
}

// ---------- small helpers ----------

func randURLSafe(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func snippet(b []byte) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
