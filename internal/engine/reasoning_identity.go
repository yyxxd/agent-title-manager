// Adapted from Magpie internal/catalog/catalog.go and samemodel.go at
// 107d2dd3b3888f1d2e71255064a295152b77e1df (MIT, see LICENSE.magpie).
package engine

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var reasoningChannelWord = regexp.MustCompile(`^[a-z]{2,24}-`)
var reasoningVariant = regexp.MustCompile(`(?i)-(minimal|low|medium|high|xhigh|max|thinking|fast)$`)
var reasoningDateSuffix = regexp.MustCompile(`-20[0-9]{2}-[0-9]{2}-[0-9]{2}$`)

func bareReasoningID(id string) string {
	return strings.ToLower(id[strings.LastIndexByte(id, '/')+1:])
}

func reasoningLookupForms(id string) []string {
	forms := []string{id}
	for _, region := range []string{"global.", "us.", "us-gov.", "eu.", "apac.", "jp.", "au.", "ca.", "in."} {
		if rest, ok := strings.CutPrefix(id, region); ok && strings.Contains(rest, ".") {
			return append(forms, reasoningLookupForms(rest)...)
		}
	}
	if at := strings.IndexByte(id, '('); at > 0 && strings.HasSuffix(id, ")") {
		id = id[:at]
		forms = append(forms, id)
	}
	if at := strings.IndexByte(id, ':'); at > 0 {
		forms = append(forms, id[:at])
	}
	return forms
}

func (c reasoningLookup) knownID(id string) bool {
	for _, key := range reasoningLookupForms(id) {
		if c.listed[key] || c.canonical[key] {
			return true
		}
	}
	return false
}

func (c reasoningLookup) renamedID(id string) string {
	if c.knownID(id) {
		return id
	}
	base := withoutReasoningWindow(id)
	if base != id && c.knownID(base) {
		return base
	}
	if prefix := reasoningChannelWord.FindString(base); prefix != "" {
		rest := base[len(prefix):]
		if strings.ContainsAny(rest, "0123456789") && c.knownID(rest) {
			return rest
		}
	}
	return id
}

func withoutReasoningWindow(id string) string {
	at := strings.LastIndexByte(id, '[')
	if at <= 0 || !strings.HasSuffix(id, "]") {
		return id
	}
	mark := id[at+1 : len(id)-1]
	if len(mark) < 2 || !strings.ContainsRune("km", rune(mark[len(mark)-1])) {
		return id
	}
	num := mark[:len(mark)-1]
	if strings.Trim(num, "0123456789.") != "" {
		return id
	}
	if n, err := strconv.ParseFloat(num, 64); err == nil && n > 0 {
		return id[:at]
	}
	return id
}

func withoutReasoningTag(id string) string {
	name := strings.TrimSpace(id)
	if withoutReasoningWindow(name) != name {
		return id
	}
	for _, pair := range [][2]string{{"(", ")"}, {"[", "]"}, {"（", "）"}, {"【", "】"}, {"「", "」"}} {
		if at := strings.LastIndex(name, pair[0]); at > 0 && strings.HasSuffix(name, pair[1]) &&
			(pair[0] != "[" || name[at-1] == ' ') {
			name = strings.TrimSpace(name[:at])
			break
		}
		if at := strings.Index(name, pair[1]); at > 0 && strings.HasPrefix(name, pair[0]) && at+len(pair[1]) < len(name) {
			name = strings.TrimSpace(name[at+len(pair[1]):])
			break
		}
	}
	name = strings.Trim(name, " -_·.")
	if strings.ContainsFunc(name, unicode.IsLetter) {
		return name
	}
	return id
}

func reasoningFamilyID(model string) string {
	parts := strings.Split(model, "-")
	versioned, named := false, false
	for i, part := range parts {
		version := strings.TrimPrefix(part, "v")
		if version != "" && version[0] != '.' && strings.Trim(version, "0123456789.") == "" {
			parts[i], versioned = "#", true
		} else {
			named = true
		}
	}
	if versioned && named {
		return strings.Join(parts, "-")
	}
	return ""
}
