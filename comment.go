package cfsync

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// defaultCommentFormat is the upstream ownership marker, so records created
// before comments were configurable keep their exact comment.
const defaultCommentFormat = "managed-by=cfsync instance={instance}"

// maxCommentLength is Cloudflare's limit on Free zones; longer comments are
// rejected by the API.
const maxCommentLength = 100

// Placeholders a comment format may use.
var commentFields = map[string]bool{
	"instance": true, // cloudflare.instanceId
	"host":     true, // the record's hostname
	"service":  true, // Traefik service name(s) of the host's routers, without @provider
	"router":   true, // router name(s), as Traefik's API shows them
	"provider": true, // provider(s) of the host's routers (docker, file, ...)
	"mode":     true, // ddns or tunnel
}

type commentPart struct {
	literal string
	field   string // set for a placeholder, empty for a literal
}

// commentFormat renders the comment of a managed record, and recognises the
// comments of records this instance owns.
type commentFormat struct {
	parts []commentPart
	// owner matches a rendered comment: placeholders become wildcards,
	// except {instance}, which must be this instance's ID.
	owner *regexp.Regexp
	// hostGroups are the submatch indexes of {host} placeholders, which must
	// equal the record's name.
	hostGroups []int
}

func parseCommentFormat(format, instanceID string) (*commentFormat, error) {
	if strings.TrimSpace(format) == "" {
		format = defaultCommentFormat
	}
	cf := &commentFormat{}
	rest := format
	for rest != "" {
		open := strings.IndexByte(rest, '{')
		if open < 0 {
			cf.parts = append(cf.parts, commentPart{literal: rest})
			break
		}
		if open > 0 {
			cf.parts = append(cf.parts, commentPart{literal: rest[:open]})
		}
		end := strings.IndexByte(rest[open:], '}')
		if end < 0 {
			return nil, fmt.Errorf("unclosed '{' in %q", format)
		}
		name := rest[open+1 : open+end]
		if !commentFields[name] {
			return nil, fmt.Errorf("unknown placeholder {%s} in %q (known: %s)", name, format, knownCommentFields())
		}
		cf.parts = append(cf.parts, commentPart{field: name})
		rest = rest[open+end+1:]
	}

	hasInstance := false
	var pattern strings.Builder
	pattern.WriteString("^")
	group := 0
	for _, p := range cf.parts {
		switch p.field {
		case "":
			if strings.Contains(p.literal, "}") {
				return nil, fmt.Errorf("unmatched '}' in %q", format)
			}
			pattern.WriteString(regexp.QuoteMeta(p.literal))
		case "instance":
			hasInstance = true
			pattern.WriteString(regexp.QuoteMeta(instanceID))
		default:
			group++
			pattern.WriteString("(.*)")
			if p.field == "host" {
				cf.hostGroups = append(cf.hostGroups, group)
			}
		}
	}
	pattern.WriteString("$")
	if !hasInstance {
		return nil, errors.New("must contain {instance}, so instances sharing an account don't claim each other's records")
	}

	owner, err := regexp.Compile(pattern.String())
	if err != nil {
		return nil, err
	}
	cf.owner = owner
	return cf, nil
}

func knownCommentFields() string {
	var names []string
	for n := range commentFields {
		names = append(names, "{"+n+"}")
	}
	sort.Strings(names)
	return strings.Join(names, " ")
}

// render fills in the placeholders. Fields missing from values render empty.
func (cf *commentFormat) render(values map[string]string) string {
	var b strings.Builder
	for _, p := range cf.parts {
		if p.field == "" {
			b.WriteString(p.literal)
			continue
		}
		b.WriteString(values[p.field])
	}
	return b.String()
}

// owns reports whether comment is one this format would write for a record
// named name.
func (cf *commentFormat) owns(comment, name string) bool {
	m := cf.owner.FindStringSubmatch(comment)
	if m == nil {
		return false
	}
	for _, g := range cf.hostGroups {
		if !strings.EqualFold(m[g], name) {
			return false
		}
	}
	return true
}

// commentValues are the placeholder values for a target.
func commentValues(t target, instanceID string) map[string]string {
	return map[string]string{
		"instance": instanceID,
		"host":     t.Host,
		"service":  strings.Join(t.Services, ","),
		"router":   strings.Join(t.Routers, ","),
		"provider": strings.Join(t.Providers, ","),
		"mode":     t.Mode,
	}
}

// splitProviderName splits Traefik's "name@provider" form.
func splitProviderName(qualified string) (string, string) {
	if i := strings.LastIndexByte(qualified, '@'); i >= 0 {
		return qualified[:i], qualified[i+1:]
	}
	return qualified, ""
}
