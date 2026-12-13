package mcp

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/pluginoauth"
	"github.com/DarlingGoose/lma/internal/tunnel"
)

func (s Service) resolveStaticCallAuth(ctx context.Context, auth *tunnel.MCPAuthMetadata, callerID, ownerID, connectorID, projectID string) (*CallAuth, error) {
	if s.OAuthResolver == nil || auth == nil || auth.CredentialKey == "" {
		return nil, pluginoauth.ErrAuthRequired
	}
	userID := ownerID
	if auth.CredentialScope == "caller" {
		userID = callerID
	} else if callerID != ownerID {
		// A shared caller cannot select an owner's project-specific account.
		projectID = ""
	}
	backend, _, err := s.OAuthResolver.ResolveBackend(ctx, userID)
	if err != nil {
		return nil, err
	}
	cred, err := pluginoauth.ResolveStaticCredential(ctx, backend, userID, auth.CredentialKey, projectID, connectorID)
	if errors.Is(err, datastore.ErrNotFound) {
		return nil, pluginoauth.ErrAuthRequired
	}
	if err != nil {
		return nil, err
	}
	if cred.Kind != auth.Type {
		return nil, pluginoauth.ErrAuthRequired
	}
	if callerID != ownerID && auth.CredentialScope == "caller" {
		trusted := false
		for _, id := range cred.TrustedConnectors {
			if id == connectorID {
				trusted = true
				break
			}
		}
		if !trusted {
			return nil, pluginoauth.ErrTrustRequired
		}
	}
	if auth.ResourceURL != "" {
		u, err := url.Parse(auth.ResourceURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return nil, pluginoauth.ErrAuthRequired
		}
		origin := u.Scheme + "://" + u.Host
		if !strings.EqualFold(cred.AllowedOrigin, origin) {
			return nil, pluginoauth.ErrAuthRequired
		}
	} else if cred.AllowedOrigin != "" {
		return nil, pluginoauth.ErrAuthRequired
	}
	if strings.ContainsAny(cred.Secret, "\r\n") {
		return nil, pluginoauth.ErrAuthRequired
	}
	if cred.Kind == "basic" {
		return &CallAuth{AccessToken: base64.StdEncoding.EncodeToString([]byte(cred.Username + ":" + cred.Secret)), TokenType: "Basic"}, nil
	}
	return &CallAuth{AccessToken: cred.Secret, TokenType: "Bearer"}, nil
}

func oauthOriginMatches(credentialResourceURL, advertisedResourceURL string) bool {
	if advertisedResourceURL == "" {
		return true
	}
	credential, cerr := url.Parse(credentialResourceURL)
	advertised, aerr := url.Parse(advertisedResourceURL)
	return cerr == nil && aerr == nil && credential.Scheme != "" && credential.Host != "" &&
		strings.EqualFold(credential.Scheme, advertised.Scheme) && strings.EqualFold(credential.Host, advertised.Host)
}
