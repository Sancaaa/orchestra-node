package k3s

import (
	"errors"
	"sort"
	"time"
)

type eventItemJSON struct {
	Metadata struct {
		Namespace         string `json:"namespace"`
		CreationTimestamp string `json:"creationTimestamp"`
	} `json:"metadata"`
	Type           string `json:"type"`
	Reason         string `json:"reason"`
	Message        string `json:"message"`
	Count          int    `json:"count"`
	LastTimestamp  string `json:"lastTimestamp"`
	EventTime      string `json:"eventTime"`
	InvolvedObject struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"involvedObject"`
}

func parseAndLimitEvents(items []eventItemJSON, limit int) []Event {
	type timed struct {
		event Event
		at    time.Time
	}
	all := make([]timed, 0, len(items))
	for _, item := range items {
		last := item.LastTimestamp
		if last == "" {
			last = item.EventTime
		}
		if last == "" {
			last = item.Metadata.CreationTimestamp
		}
		at, _ := time.Parse(time.RFC3339, last)
		count := item.Count
		if count == 0 {
			count = 1
		}
		all = append(all, timed{at: at, event: Event{
			Namespace: item.Metadata.Namespace,
			Type:      item.Type,
			Reason:    item.Reason,
			Object:    item.InvolvedObject.Kind + "/" + item.InvolvedObject.Name,
			Message:   item.Message,
			Count:     count,
			Last:      last,
		}})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].at.After(all[j].at) })

	events := []Event{}
	for i := 0; i < len(all) && i < limit; i++ {
		events = append(events, all[i].event)
	}
	return events
}

// Events lists the newest events of a namespace, or of all of them. Events are
// where Kubernetes says why a pod is Pending or a pull failed, so they are the
// first place to look when something is wrong.
func (m *Manager) Events(cmds *Commands, namespace string, limit int) ([]Event, error) {
	nsArgs, err := namespaceArgs(namespace)
	if err != nil {
		return nil, err
	}
	if limit < 1 || limit > 500 {
		return nil, errors.New("limit must be between 1 and 500")
	}

	var list struct {
		Items []eventItemJSON `json:"items"`
	}
	if err := m.kubectlJSON(cmds, &list, append([]string{"get", "events"}, nsArgs...)...); err != nil {
		return nil, err
	}
	return parseAndLimitEvents(list.Items, limit), nil
}
