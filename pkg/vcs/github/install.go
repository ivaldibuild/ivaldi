package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ivaldibuild/ivaldi/pkg/vcs"
)

// InstallURL returns the page where a person installs the App. The App must
// have "Request user authorization (OAuth) during installation" turned on,
// so GitHub sends the person back to its callback URL with an authorization
// code, the installation ID, and state.
func (c *Client) InstallURL(state string) string {
	apps := "/apps/"
	if c.webHost != "github.com" {
		apps = "/github-apps/"
	}
	return c.webURL + apps + url.PathEscape(c.slug) + "/installations/new?" + url.Values{"state": {state}}.Encode()
}

// AuthorizeURL returns the page where a person authorizes the App, for an
// account where it is already installed: GitHub's install page has nothing to
// save there, so it never sends the person back.
func (c *Client) AuthorizeURL(state string) string {
	return c.authorizeURL(url.Values{"state": {state}})
}

// VerifyAccountURL returns the page where a person authorizes the App to say
// which GitHub account is theirs. GitHub otherwise goes straight back with
// the account signed in there, so this asks it to let them choose.
func (c *Client) VerifyAccountURL(state string) string {
	return c.authorizeURL(url.Values{"state": {state}, "prompt": {"select_account"}})
}

func (c *Client) authorizeURL(query url.Values) string {
	query.Set("client_id", c.clientID)
	if c.callbackURL != "" {
		query.Set("redirect_uri", c.callbackURL)
	}
	return c.webURL + "/login/oauth/authorize?" + query.Encode()
}

// Installations exchanges the authorization code for the person's user token,
// and returns this App's installations that the person can access.
func (c *Client) Installations(ctx context.Context, code string) ([]vcs.Installation, error) {
	userToken, accessible, err := c.accessibleInstallations(ctx, code)
	if err != nil {
		return nil, err
	}
	installations := make([]vcs.Installation, 0, len(accessible))
	for _, inst := range accessible {
		installation, err := c.installation(ctx, userToken, inst)
		if err != nil {
			return nil, err
		}
		installations = append(installations, installation)
	}
	return installations, nil
}

// VerifyInstallation returns the installation only if it is one of this
// App's installations that the person can access. The installation ID in the
// callback comes through the browser, so it proves nothing on its own.
func (c *Client) VerifyInstallation(ctx context.Context, code, installationID string) (vcs.Installation, error) {
	userToken, accessible, err := c.accessibleInstallations(ctx, code)
	if err != nil {
		return vcs.Installation{}, err
	}
	for _, inst := range accessible {
		if strconv.FormatInt(inst.ID, 10) == installationID {
			return c.installation(ctx, userToken, inst)
		}
	}
	return vcs.Installation{}, fmt.Errorf("%w: the GitHub user cannot access installation %s", vcs.ErrUnauthorized, installationID)
}

// VerifyAccount exchanges the authorization code for the person's user token
// and reads whose it is.
func (c *Client) VerifyAccount(ctx context.Context, code string) (vcs.Account, error) {
	if code == "" {
		return vcs.Account{}, fmt.Errorf("%w: an authorization code is required", vcs.ErrUnauthorized)
	}
	userToken, err := c.exchangeCode(ctx, code)
	if err != nil {
		return vcs.Account{}, err
	}
	var user struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	if err := c.get(ctx, userToken, c.apiURL+"/user", &user); err != nil {
		return vcs.Account{}, err
	}
	if user.ID == 0 || user.Login == "" {
		return vcs.Account{}, fmt.Errorf("%w: GitHub did not say whose account it is", vcs.ErrUnavailable)
	}
	return vcs.Account{
		Provider:   vcs.ProviderGitHub,
		HostURL:    c.webURL,
		ExternalID: strconv.FormatInt(user.ID, 10),
		Username:   user.Login,
	}, nil
}

type userInstallation struct {
	ID      int64 `json:"id"`
	AppID   int64 `json:"app_id"`
	Account struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"account"`
}

type userInstallationsResponse struct {
	Installations []userInstallation `json:"installations"`
}

// accessibleInstallations returns the person's user token and this App's
// installations that GitHub lists for them.
func (c *Client) accessibleInstallations(ctx context.Context, code string) (string, []userInstallation, error) {
	if code == "" {
		return "", nil, fmt.Errorf("%w: an authorization code is required", vcs.ErrUnauthorized)
	}
	userToken, err := c.exchangeCode(ctx, code)
	if err != nil {
		return "", nil, err
	}
	var accessible []userInstallation
	next := c.apiURL + "/user/installations?per_page=100"
	for next != "" {
		var page userInstallationsResponse
		header, err := c.getWithHeader(ctx, userToken, next, &page)
		if err != nil {
			return "", nil, err
		}
		for _, inst := range page.Installations {
			if inst.AppID == c.appID {
				accessible = append(accessible, inst)
			}
		}
		if next, err = c.next(header); err != nil {
			return "", nil, err
		}
	}
	return userToken, accessible, nil
}

func (c *Client) installation(ctx context.Context, userToken string, inst userInstallation) (vcs.Installation, error) {
	access, err := c.accountAccess(ctx, userToken, inst)
	if err != nil {
		return vcs.Installation{}, err
	}
	return vcs.Installation{
		Provider:       vcs.ProviderGitHub,
		HostURL:        c.webURL,
		InstallationID: strconv.FormatInt(inst.ID, 10),
		AccountName:    inst.Account.Login,
		Access:         access,
	}, nil
}

// accountAccess says whether the person owns the installation's account:
// their own user account, or an organization where they are an owner, whose
// role GitHub calls "admin". Reading that role needs the App's "Members"
// organization permission; GitHub answers 403 without it.
func (c *Client) accountAccess(ctx context.Context, userToken string, inst userInstallation) (vcs.Access, error) {
	switch inst.Account.Type {
	case "User":
		var user struct {
			ID int64 `json:"id"`
		}
		if err := c.get(ctx, userToken, c.apiURL+"/user", &user); err != nil {
			return "", err
		}
		if user.ID != 0 && user.ID == inst.Account.ID {
			return vcs.AccessOwner, nil
		}
		return vcs.AccessMember, nil
	case "Organization":
		var membership struct {
			State string `json:"state"`
			Role  string `json:"role"`
		}
		err := c.get(ctx, userToken, c.apiURL+"/user/memberships/orgs/"+url.PathEscape(inst.Account.Login), &membership)
		switch {
		case errors.Is(err, vcs.ErrNotFound):
			return vcs.AccessMember, nil
		case errors.Is(err, vcs.ErrUnauthorized):
			return vcs.AccessUnverified, nil
		case err != nil:
			return "", err
		}
		if membership.State == "active" && membership.Role == "admin" {
			return vcs.AccessOwner, nil
		}
		return vcs.AccessMember, nil
	}
	return vcs.AccessUnverified, nil
}

// exchangeCode trades the authorization code GitHub sent back for the
// person's user token. Ivaldi uses it once, to list their installations or
// read whose account it is, and does not keep it.
func (c *Client) exchangeCode(ctx context.Context, code string) (string, error) {
	form := url.Values{"client_id": {c.clientID}, "client_secret": {c.clientSecret}, "code": {code}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.webURL+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("github: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %w", vcs.ErrUnavailable, err)
	}
	defer res.Body.Close()
	// GitHub answers a refused code with 200 and an error field.
	var body struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := decodeResponse(res, &body); err != nil {
		return "", err
	}
	if body.Error != "" || body.AccessToken == "" {
		return "", fmt.Errorf("%w: GitHub refused the authorization code (%s)", vcs.ErrUnauthorized, body.Error)
	}
	return body.AccessToken, nil
}
