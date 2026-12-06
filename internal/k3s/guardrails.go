package k3s

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	GuardrailPass    = "pass"
	GuardrailWarning = "warning"
	GuardrailBlocked = "blocked"
)

// ManifestCheck is the structured guardrail verdict for a Kubernetes YAML/JSON
// manifest before it is applied.
type ManifestCheck struct {
	Status string   `json:"status"`
	Items  []string `json:"items"`
}

// CheckManifest parses one or more YAML/JSON Kubernetes resource documents and
// evaluates security and resource safety guardrails.
func CheckManifest(manifest string) ManifestCheck {
	trimmed := strings.TrimSpace(manifest)
	if trimmed == "" {
		return ManifestCheck{Status: GuardrailBlocked, Items: []string{"The manifest is empty."}}
	}

	docs, err := parseManifestDocs(trimmed)
	if err != nil {
		return ManifestCheck{Status: GuardrailBlocked, Items: []string{err.Error()}}
	}
	if len(docs) == 0 {
		return ManifestCheck{Status: GuardrailBlocked, Items: []string{"The manifest contains no resource documents."}}
	}

	var blocked []string
	var warnings []string

	for i, rawDoc := range docs {
		doc, ok := rawDoc.(map[string]any)
		if !ok {
			blocked = append(blocked, fmt.Sprintf("Document %d must be a Kubernetes object mapping.", i+1))
			continue
		}
		kind := strField(doc, "kind")
		if kind == "" {
			blocked = append(blocked, fmt.Sprintf("Document %d is missing required field \"kind\".", i+1))
			continue
		}
		if kind == "List" || strings.HasSuffix(kind, "List") {
			if items, ok := doc["items"].([]any); ok {
				for _, item := range items {
					if m, ok := item.(map[string]any); ok {
						warnings = append(warnings, checkResourceDoc(m)...)
					}
				}
			}
			continue
		}
		warnings = append(warnings, checkResourceDoc(doc)...)
	}

	if len(blocked) > 0 {
		return ManifestCheck{Status: GuardrailBlocked, Items: blocked}
	}
	if len(warnings) > 0 {
		return ManifestCheck{Status: GuardrailWarning, Items: warnings}
	}
	return ManifestCheck{Status: GuardrailPass, Items: []string{}}
}

func checkResourceDoc(doc map[string]any) []string {
	kind := strField(doc, "kind")
	name := nestedStr(doc, "metadata", "name")
	if name == "" {
		name = "unnamed"
	}
	label := kind + "/" + name

	podSpec := extractPodSpec(kind, doc)
	if podSpec == nil {
		return nil
	}

	var warnings []string
	if boolField(podSpec["hostNetwork"]) {
		warnings = append(warnings, label+": hostNetwork is enabled.")
	}
	if boolField(podSpec["hostPID"]) {
		warnings = append(warnings, label+": hostPID is enabled.")
	}
	if vols, ok := podSpec["volumes"].([]any); ok {
		for idx, rawVol := range vols {
			vol, ok := rawVol.(map[string]any)
			if !ok {
				continue
			}
			if _, hasHostPath := vol["hostPath"]; hasHostPath {
				vName := strField(vol, "name")
				if vName == "" {
					vName = fmt.Sprintf("#%d", idx+1)
				}
				warnings = append(warnings, fmt.Sprintf("%s: volume %q mounts a hostPath.", label, vName))
			}
		}
	}
	if podSC, ok := podSpec["securityContext"].(map[string]any); ok {
		if runsAsRoot(podSC["runAsUser"]) {
			warnings = append(warnings, label+": pod securityContext sets runAsUser: 0 (root).")
		}
	}

	for _, group := range []struct {
		key            string
		checkResources bool
	}{
		{"containers", true},
		{"initContainers", true},
		{"ephemeralContainers", false},
	} {
		list, ok := podSpec[group.key].([]any)
		if !ok {
			continue
		}
		for idx, rawC := range list {
			c, ok := rawC.(map[string]any)
			if !ok {
				continue
			}
			cname := strField(c, "name")
			if cname == "" {
				cname = fmt.Sprintf("%s[%d]", group.key, idx)
			}
			cLabel := fmt.Sprintf("%s container %q", label, cname)

			if sc, ok := c["securityContext"].(map[string]any); ok {
				if boolField(sc["privileged"]) {
					warnings = append(warnings, cLabel+": privileged mode is enabled.")
				}
				if runsAsRoot(sc["runAsUser"]) {
					warnings = append(warnings, cLabel+": runs as UID 0 (root).")
				}
			}

			if img := strField(c, "image"); img != "" && usesLatestTag(img) {
				warnings = append(warnings, fmt.Sprintf("%s: image %q uses :latest or has no pinned tag.", cLabel, img))
			}

			if group.checkResources {
				if missing := missingResources(c["resources"]); len(missing) > 0 {
					warnings = append(warnings, fmt.Sprintf("%s: missing resources (%s).", cLabel, strings.Join(missing, ", ")))
				}
			}
		}
	}

	return warnings
}

func extractPodSpec(kind string, doc map[string]any) map[string]any {
	spec, _ := doc["spec"].(map[string]any)
	if spec == nil {
		return nil
	}
	switch kind {
	case "Pod":
		return spec
	case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job", "ReplicationController":
		return nestedMap(spec, "template", "spec")
	case "CronJob":
		return nestedMap(spec, "jobTemplate", "spec", "template", "spec")
	default:
		return nil
	}
}

func nestedMap(m map[string]any, keys ...string) map[string]any {
	cur := m
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, _ := cur[k].(map[string]any)
		cur = next
	}
	return cur
}

func nestedStr(m map[string]any, keys ...string) string {
	if len(keys) == 0 {
		return ""
	}
	if len(keys) > 1 {
		m = nestedMap(m, keys[:len(keys)-1]...)
	}
	if m == nil {
		return ""
	}
	return strField(m, keys[len(keys)-1])
}

func strField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	default:
		return ""
	}
}

func boolField(v any) bool {
	b, ok := v.(bool)
	return ok && b
}

func runsAsRoot(v any) bool {
	switch t := v.(type) {
	case int64:
		return t == 0
	case int:
		return t == 0
	case float64:
		return t == 0
	case string:
		return strings.TrimSpace(t) == "0"
	default:
		return false
	}
}

func usesLatestTag(image string) bool {
	if strings.Contains(image, "@") {
		return false
	}
	lastSlash := strings.LastIndex(image, "/")
	tail := image[lastSlash+1:]
	colon := strings.LastIndex(tail, ":")
	if colon < 0 {
		return true
	}
	return tail[colon+1:] == "latest"
}

func missingResources(raw any) []string {
	res, _ := raw.(map[string]any)
	var missing []string
	for _, section := range []string{"requests", "limits"} {
		sec, _ := res[section].(map[string]any)
		for _, field := range []string{"cpu", "memory"} {
			if sec == nil || strField(sec, field) == "" {
				missing = append(missing, section+"."+field)
			}
		}
	}
	return missing
}

// ------------------------------------------------ minimal stdlib YAML/JSON parser

type yamlLine struct {
	num     int
	indent  int
	text    string // leading whitespace and trailing comment stripped
	rawLine string // raw line without CR (used inside block scalars)
}

func parseManifestDocs(input string) ([]any, error) {
	normalized := strings.ReplaceAll(input, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	rawLines := strings.Split(normalized, "\n")

	var docChunks [][]string
	var cur []string
	inBlock := false
	blockIndent := -1

	flush := func() {
		for _, l := range cur {
			if stripYAMLComment(strings.TrimSpace(l)) != "" {
				docChunks = append(docChunks, cur)
				break
			}
		}
		cur = nil
	}

	for i, raw := range rawLines {
		if strings.Contains(raw, "\t") {
			trimmedLead := strings.TrimLeft(raw, " ")
			if strings.HasPrefix(trimmedLead, "\t") && !inBlock {
				return nil, fmt.Errorf("YAML line %d uses tabs for indentation; use spaces", i+1)
			}
		}
		lead := countLeadingSpaces(raw)
		trimmed := strings.TrimSpace(raw)

		if inBlock {
			if trimmed == "" || lead > blockIndent {
				cur = append(cur, raw)
				continue
			}
			inBlock = false
			blockIndent = -1
		}

		if isDocSep(trimmed, "---") {
			flush()
			continue
		}
		if isDocSep(trimmed, "...") {
			flush()
			continue
		}

		noComment := stripYAMLComment(trimmed)
		if isBlockScalarHeader(noComment) {
			inBlock = true
			blockIndent = lead
		}
		cur = append(cur, raw)
	}
	flush()

	var docs []any
	for _, chunk := range docChunks {
		doc, err := parseSingleDoc(chunk)
		if err != nil {
			return nil, err
		}
		if doc != nil {
			docs = append(docs, doc)
		}
	}
	return docs, nil
}

func isDocSep(trimmed, marker string) bool {
	if trimmed == marker {
		return true
	}
	return strings.HasPrefix(trimmed, marker) && len(trimmed) > len(marker) && (trimmed[len(marker)] == ' ' || trimmed[len(marker)] == '#')
}

func isBlockScalarHeader(noComment string) bool {
	idx := strings.IndexByte(noComment, ':')
	var after string
	if idx >= 0 {
		after = strings.TrimSpace(noComment[idx+1:])
	} else if strings.HasPrefix(noComment, "- ") {
		after = strings.TrimSpace(noComment[2:])
	}
	return after == "|" || after == "|-" || after == "|+" || after == ">" || after == ">-" || after == ">+"
}

func parseSingleDoc(rawLines []string) (any, error) {
	joined := strings.TrimSpace(strings.Join(rawLines, "\n"))
	if strings.HasPrefix(joined, "{") || strings.HasPrefix(joined, "[") {
		var v any
		dec := json.NewDecoder(strings.NewReader(joined))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			return nil, fmt.Errorf("invalid JSON manifest: %w", err)
		}
		return normalizeJSONNumbers(v), nil
	}

	var lines []yamlLine
	for idx, raw := range rawLines {
		lead := countLeadingSpaces(raw)
		text := stripYAMLComment(strings.TrimSpace(raw))
		lines = append(lines, yamlLine{num: idx + 1, indent: lead, text: text, rawLine: raw})
	}

	pos := skipEmptyYAML(lines, 0)
	if pos >= len(lines) {
		return nil, nil
	}
	val, nextPos, err := parseYAMLNode(lines, pos, lines[pos].indent, false)
	if err != nil {
		return nil, err
	}
	nextPos = skipEmptyYAML(lines, nextPos)
	if nextPos < len(lines) {
		return nil, fmt.Errorf("unexpected YAML content at line %d: %s", lines[nextPos].num, lines[nextPos].text)
	}
	return val, nil
}

func normalizeJSONNumbers(v any) any {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	case map[string]any:
		for k, val := range t {
			t[k] = normalizeJSONNumbers(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = normalizeJSONNumbers(val)
		}
		return t
	default:
		return v
	}
}

func parseYAMLNode(lines []yamlLine, pos int, indent int, allowSameIndentSeq bool) (any, int, error) {
	pos = skipEmptyYAML(lines, pos)
	if pos >= len(lines) {
		return nil, pos, nil
	}
	l := lines[pos]
	if isSequenceLine(l.text) {
		if l.indent < indent && !(allowSameIndentSeq && l.indent == indent) {
			return nil, pos, nil
		}
		return parseYAMLSeq(lines, pos, l.indent)
	}
	if _, _, ok := splitYAMLKeyVal(l.text); ok {
		return parseYAMLMap(lines, pos, l.indent)
	}
	if strings.HasPrefix(l.text, "{") || strings.HasPrefix(l.text, "[") {
		return parseFlowFromLines(lines, pos)
	}
	return parseYAMLScalar(l.text), pos + 1, nil
}

func parseYAMLSeq(lines []yamlLine, pos int, seqIndent int) ([]any, int, error) {
	var out []any
	for pos < len(lines) {
		pos = skipEmptyYAML(lines, pos)
		if pos >= len(lines) {
			break
		}
		l := lines[pos]
		if l.indent < seqIndent || (l.indent == seqIndent && !isSequenceLine(l.text)) {
			break
		}
		if l.indent > seqIndent {
			return nil, pos, fmt.Errorf("unexpected indentation at line %d", l.num)
		}

		rest := strings.TrimSpace(l.text[1:])
		if rest == "" {
			next := skipEmptyYAML(lines, pos+1)
			if next < len(lines) && lines[next].indent > seqIndent {
				val, nextPos, err := parseYAMLNode(lines, next, lines[next].indent, false)
				if err != nil {
					return nil, nextPos, err
				}
				out = append(out, val)
				pos = nextPos
			} else {
				out = append(out, nil)
				pos++
			}
			continue
		}

		if strings.HasPrefix(rest, "{") || strings.HasPrefix(rest, "[") {
			val, nextPos, err := parseFlowSliceItem(lines, pos, rest)
			if err != nil {
				return nil, nextPos, err
			}
			out = append(out, val)
			pos = nextPos
			continue
		}

		if _, _, ok := splitYAMLKeyVal(rest); ok {
			// Sequence item starting inline map: `- name: web` followed by sibling keys at itemIndent.
			dashCol := strings.IndexByte(l.rawLine, '-')
			keyIndent := dashCol + 1 + countLeadingSpaces(l.rawLine[dashCol+1:])
			inlineLine := yamlLine{num: l.num, indent: keyIndent, text: rest, rawLine: strings.Repeat(" ", keyIndent) + rest}
			saved := lines[pos]
			lines[pos] = inlineLine
			val, nextPos, err := parseYAMLMap(lines, pos, keyIndent)
			lines[pos] = saved
			if err != nil {
				return nil, nextPos, err
			}
			out = append(out, val)
			pos = nextPos
			continue
		}

		if isBlockScalarMarker(rest) {
			val, nextPos := consumeBlockScalar(lines, pos+1, seqIndent)
			out = append(out, val)
			pos = nextPos
			continue
		}

		out = append(out, parseYAMLScalar(rest))
		pos++
	}
	return out, pos, nil
}

func parseYAMLMap(lines []yamlLine, pos int, mapIndent int) (map[string]any, int, error) {
	out := make(map[string]any)
	for pos < len(lines) {
		pos = skipEmptyYAML(lines, pos)
		if pos >= len(lines) {
			break
		}
		l := lines[pos]
		if l.indent < mapIndent {
			break
		}
		if l.indent > mapIndent {
			return nil, pos, fmt.Errorf("unexpected indentation at line %d", l.num)
		}
		if isSequenceLine(l.text) {
			break
		}
		rawKey, rawVal, ok := splitYAMLKeyVal(l.text)
		if !ok {
			return nil, pos, fmt.Errorf("expected key: value at line %d: %s", l.num, l.text)
		}
		key := unquoteYAML(rawKey)
		if rawVal == "" {
			next := skipEmptyYAML(lines, pos+1)
			if next < len(lines) && (lines[next].indent > mapIndent || (lines[next].indent == mapIndent && isSequenceLine(lines[next].text))) {
				val, nextPos, err := parseYAMLNode(lines, next, lines[next].indent, true)
				if err != nil {
					return nil, nextPos, err
				}
				out[key] = val
				pos = nextPos
			} else {
				out[key] = nil
				pos++
			}
			continue
		}
		if isBlockScalarMarker(rawVal) {
			val, nextPos := consumeBlockScalar(lines, pos+1, mapIndent)
			out[key] = val
			pos = nextPos
			continue
		}
		if strings.HasPrefix(rawVal, "{") || strings.HasPrefix(rawVal, "[") {
			val, nextPos, err := parseFlowValue(lines, pos, rawVal)
			if err != nil {
				return nil, nextPos, err
			}
			out[key] = val
			pos = nextPos
			continue
		}
		out[key] = parseYAMLScalar(rawVal)
		pos++
	}
	return out, pos, nil
}

func consumeBlockScalar(lines []yamlLine, pos int, parentIndent int) (string, int) {
	var collected []string
	contentIndent := -1
	for pos < len(lines) {
		raw := lines[pos].rawLine
		if strings.TrimSpace(raw) == "" {
			collected = append(collected, "")
			pos++
			continue
		}
		lead := countLeadingSpaces(raw)
		if lead <= parentIndent {
			break
		}
		if contentIndent < 0 {
			contentIndent = lead
		}
		if lead >= contentIndent {
			collected = append(collected, raw[contentIndent:])
		} else {
			collected = append(collected, strings.TrimSpace(raw))
		}
		pos++
	}
	return strings.TrimRight(strings.Join(collected, "\n"), "\n"), pos
}

func parseFlowFromLines(lines []yamlLine, pos int) (any, int, error) {
	return parseFlowValue(lines, pos, lines[pos].text)
}

func parseFlowSliceItem(lines []yamlLine, pos int, first string) (any, int, error) {
	return parseFlowValue(lines, pos, first)
}

func parseFlowValue(lines []yamlLine, pos int, first string) (any, int, error) {
	buf := first
	cur := pos
	for !flowBalanced(buf) {
		cur++
		if cur >= len(lines) {
			return nil, cur, fmt.Errorf("unterminated flow value starting at line %d", lines[pos].num)
		}
		if lines[cur].text != "" {
			buf += " " + lines[cur].text
		}
	}
	v, rest, err := parseFlowLiteral(strings.TrimSpace(buf))
	if err != nil {
		return nil, cur + 1, fmt.Errorf("line %d: %w", lines[pos].num, err)
	}
	if strings.TrimSpace(rest) != "" {
		return nil, cur + 1, fmt.Errorf("unexpected trailing tokens at line %d: %s", lines[pos].num, rest)
	}
	return v, cur + 1, nil
}

func flowBalanced(s string) bool {
	depth := 0
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if quote == '"' && !escaped && ch == '\\' {
				escaped = true
				continue
			}
			if !escaped && ch == quote {
				quote = 0
			}
			escaped = false
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		}
	}
	return quote == 0 && depth <= 0
}

func parseFlowLiteral(s string) (any, string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, "", errors.New("empty flow value")
	}
	switch s[0] {
	case '{':
		out := make(map[string]any)
		rest := strings.TrimSpace(s[1:])
		if strings.HasPrefix(rest, "}") {
			return out, strings.TrimSpace(rest[1:]), nil
		}
		for {
			key, afterKey, err := parseFlowKey(rest)
			if err != nil {
				return nil, "", err
			}
			afterKey = strings.TrimSpace(afterKey)
			if !strings.HasPrefix(afterKey, ":") {
				return nil, "", errors.New("expected ':' in flow mapping")
			}
			val, afterVal, err := parseFlowLiteral(afterKey[1:])
			if err != nil {
				return nil, "", err
			}
			out[key] = val
			rest = strings.TrimSpace(afterVal)
			if strings.HasPrefix(rest, ",") {
				rest = strings.TrimSpace(rest[1:])
				if strings.HasPrefix(rest, "}") {
					return out, strings.TrimSpace(rest[1:]), nil
				}
				continue
			}
			if strings.HasPrefix(rest, "}") {
				return out, strings.TrimSpace(rest[1:]), nil
			}
			return nil, "", errors.New("expected ',' or '}' in flow mapping")
		}
	case '[':
		var out []any
		rest := strings.TrimSpace(s[1:])
		if strings.HasPrefix(rest, "]") {
			return out, strings.TrimSpace(rest[1:]), nil
		}
		for {
			val, afterVal, err := parseFlowLiteral(rest)
			if err != nil {
				return nil, "", err
			}
			out = append(out, val)
			rest = strings.TrimSpace(afterVal)
			if strings.HasPrefix(rest, ",") {
				rest = strings.TrimSpace(rest[1:])
				if strings.HasPrefix(rest, "]") {
					return out, strings.TrimSpace(rest[1:]), nil
				}
				continue
			}
			if strings.HasPrefix(rest, "]") {
				return out, strings.TrimSpace(rest[1:]), nil
			}
			return nil, "", errors.New("expected ',' or ']' in flow sequence")
		}
	case '"', '\'':
		token, rest, err := readQuotedToken(s)
		if err != nil {
			return nil, "", err
		}
		return token, rest, nil
	default:
		end := strings.IndexAny(s, ",}]")
		if end < 0 {
			return parseYAMLScalar(s), "", nil
		}
		return parseYAMLScalar(strings.TrimSpace(s[:end])), s[end:], nil
	}
}

func parseFlowKey(s string) (string, string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", errors.New("empty key in flow mapping")
	}
	if s[0] == '"' || s[0] == '\'' {
		return readQuotedToken(s)
	}
	idx := strings.IndexByte(s, ':')
	if idx <= 0 {
		return "", "", errors.New("invalid key in flow mapping")
	}
	return strings.TrimSpace(s[:idx]), s[idx:], nil
}

func readQuotedToken(s string) (string, string, error) {
	q := s[0]
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		ch := s[i]
		if q == '\'' {
			if ch == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					b.WriteByte('\'')
					i++
					continue
				}
				return b.String(), s[i+1:], nil
			}
			b.WriteByte(ch)
			continue
		}
		if ch == '\\' && i+1 < len(s) {
			i++
			b.WriteByte(s[i])
			continue
		}
		if ch == '"' {
			return b.String(), s[i+1:], nil
		}
		b.WriteByte(ch)
	}
	return "", "", errors.New("unterminated quoted string")
}

func skipEmptyYAML(lines []yamlLine, pos int) int {
	for pos < len(lines) && lines[pos].text == "" {
		pos++
	}
	return pos
}

func countLeadingSpaces(s string) int {
	n := 0
	for n < len(s) && s[n] == ' ' {
		n++
	}
	return n
}

func isSequenceLine(text string) bool {
	return text == "-" || strings.HasPrefix(text, "- ")
}

func isBlockScalarMarker(val string) bool {
	return val == "|" || val == "|-" || val == "|+" || val == ">" || val == ">-" || val == ">+"
}

func splitYAMLKeyVal(text string) (key, val string, ok bool) {
	var quote byte
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if quote != 0 {
			if quote == '"' && ch == '\\' && i+1 < len(text) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == ':' && (i+1 == len(text) || text[i+1] == ' ') {
			k := strings.TrimSpace(text[:i])
			if k == "" {
				return "", "", false
			}
			return k, strings.TrimSpace(text[i+1:]), true
		}
	}
	return "", "", false
}

func stripYAMLComment(s string) string {
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if quote == '"' && ch == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '#' && (i == 0 || s[i-1] == ' ') {
			return strings.TrimSpace(s[:i])
		}
	}
	return s
}

func unquoteYAML(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		if tok, rest, err := readQuotedToken(s); err == nil && rest == "" {
			return tok
		}
	}
	return s
}

func parseYAMLScalar(s string) any {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return unquoteYAML(s)
	}
	switch s {
	case "", "null", "~":
		return nil
	case "true", "True", "TRUE":
		return true
	case "false", "False", "FALSE":
		return false
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return i
	}
	return s
}
