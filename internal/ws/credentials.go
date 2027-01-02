package ws

import (
	"regexp"
	"strings"
)

var (
	urlScheme     = regexp.MustCompile(`^[[:alpha:]][[:alnum:]+.-]*$`)
	urlInGitError = regexp.MustCompile(`[[:alpha:]][[:alnum:]+.-]*://[^[:space:]'"<>]+`)
	gitAccount    = regexp.MustCompile(`^[[:alnum:]_.-]+$`)
)

// publicGitURL removes access parameters without interpreting or normalizing
// the repository path. This also handles malformed percent escapes in Git errors.
func publicGitURL(raw string) string {
	scheme, location, ok := strings.Cut(raw, "://")
	if !ok || !urlScheme.MatchString(scheme) {
		return raw
	}
	if i := strings.IndexAny(location, "?#"); i >= 0 {
		location = location[:i]
	}
	authority, path, slash := strings.Cut(location, "/")
	if i := strings.LastIndexByte(authority, '@'); i >= 0 {
		userInfo := authority[:i]
		if !strings.EqualFold(scheme, "ssh") || !gitAccount.MatchString(userInfo) {
			authority = authority[i+1:]
		}
	}
	if slash {
		return scheme + "://" + authority + "/" + path
	}
	return scheme + "://" + authority
}

func redactURLCredentials(text string) string {
	return urlInGitError.ReplaceAllStringFunc(text, publicGitURL)
}
