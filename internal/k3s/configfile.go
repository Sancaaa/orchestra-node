package k3s

import "strings"

// /etc/rancher/k3s/config.yaml is a flat file: "key: value" lines and a few lists
//
//	disable:
//	  - traefik
//
// That is all the dashboard ever writes, so a tiny reader for top-level lists is
// enough and no YAML library is needed (stdlib first, CLAUDE.md). A config that
// uses fancier YAML is left alone, except for the one list being changed.

// listItems returns the items of the top-level list `key:`, without quotes.
func listItems(config, key string) []string {
	var items []string
	inList := false
	for _, line := range strings.Split(config, "\n") {
		if !inList {
			// Top-level only: an indented "disable:" belongs to some other key.
			if strings.TrimRight(line, " \t") == key+":" {
				inList = true
			}
			continue
		}
		trimmed := strings.TrimSpace(line)
		item, isItem := strings.CutPrefix(trimmed, "- ")
		if !isItem {
			break // the list ends at the first line that is not "- item"
		}
		items = append(items, strings.Trim(strings.TrimSpace(item), `"'`))
	}
	return items
}

func configHasItem(config, key, item string) bool {
	for _, have := range listItems(config, key) {
		if have == item {
			return true
		}
	}
	return false
}

func configHasPrefix(config, key, prefix string) bool {
	for _, have := range listItems(config, key) {
		if strings.HasPrefix(have, prefix) {
			return true
		}
	}
	return false
}

// setConfigList changes the top-level list `key:`. Items for which owns returns
// true are removed, then add is appended. Other items stay. A list that ends up
// empty is removed, and a missing list is created when there is something to add.
// Each time it replaces what the dashboard "owns" instead of only appending, so
// pressing a toggle twice never writes an item twice.
func setConfigList(config, key string, owns func(item string) bool, add []string) string {
	lines := strings.Split(strings.TrimRight(config, "\n"), "\n")
	var out []string
	found := false

	for i := 0; i < len(lines); {
		if strings.TrimRight(lines[i], " \t") != key+":" {
			out = append(out, lines[i])
			i++
			continue
		}
		found = true
		i++
		var keep []string
		for i < len(lines) {
			item, isItem := strings.CutPrefix(strings.TrimSpace(lines[i]), "- ")
			if !isItem {
				break
			}
			item = strings.Trim(strings.TrimSpace(item), `"'`)
			if !owns(item) {
				keep = append(keep, item)
			}
			i++
		}
		out = append(out, formatList(key, append(keep, add...))...)
	}
	if !found {
		out = append(out, formatList(key, add)...)
	}
	return strings.TrimSpace(strings.Join(out, "\n")) + "\n"
}

// formatList writes a list in the form k3s documents. An empty list has no lines.
func formatList(key string, items []string) []string {
	if len(items) == 0 {
		return nil
	}
	lines := []string{key + ":"}
	for _, item := range items {
		lines = append(lines, `  - "`+item+`"`)
	}
	return lines
}
