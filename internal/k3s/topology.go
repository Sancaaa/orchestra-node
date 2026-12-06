package k3s

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Topology is the read-only resource relationship snapshot for a namespace (or
// all namespaces): Ingress -> Service -> Workload / Pod -> PVC (K10).
type Topology struct {
	Ingresses []TopoIngress  `json:"ingresses"`
	Services  []TopoService  `json:"services"`
	Workloads []TopoWorkload `json:"workloads"`
	Pods      []TopoPod      `json:"pods"`
	Claims    []TopoClaim    `json:"claims"`
}

type TopoIngress struct {
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Hosts     []string `json:"hosts"`
	Services  []string `json:"services"`
}

type TopoService struct {
	Name              string   `json:"name"`
	Namespace         string   `json:"namespace"`
	Type              string   `json:"type"`
	Ports             []string `json:"ports"`
	ReadyEndpoints    int      `json:"ready_endpoints"`
	NotReadyEndpoints int      `json:"not_ready_endpoints"`
	Pods              []string `json:"pods"`
}

type TopoWorkload struct {
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Ready     int      `json:"ready"`
	Desired   int      `json:"desired"`
	Pods      []string `json:"pods"`
}

type TopoPod struct {
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Status    string   `json:"status"`
	Ready     string   `json:"ready"`
	Node      string   `json:"node"`
	IP        string   `json:"ip"`
	Claims    []string `json:"claims"`
}

type TopoClaim struct {
	Name         string `json:"name"`
	Namespace    string `json:"namespace"`
	Status       string `json:"status"`
	Size         string `json:"size"`
	StorageClass string `json:"storage_class"`
}

// Topology queries Ingresses, Services, Endpoints, Workloads, Pods, and PVCs
// in one kubectl call and links their relationships per namespace.
func (m *Manager) Topology(cmds *Commands, namespace string) (Topology, error) {
	nsArgs, err := namespaceArgs(namespace)
	if err != nil {
		return Topology{}, err
	}

	out := Topology{
		Ingresses: []TopoIngress{},
		Services:  []TopoService{},
		Workloads: []TopoWorkload{},
		Pods:      []TopoPod{},
		Claims:    []TopoClaim{},
	}

	var list struct {
		Items []json.RawMessage `json:"items"`
	}
	args := append([]string{"get", "ingresses,services,endpoints,deployments,statefulsets,daemonsets,pods,pvc"}, nsArgs...)
	if err := m.kubectlJSON(cmds, &list, args...); err != nil {
		return out, err
	}

	type epInfo struct {
		ready    int
		notReady int
		pods     map[string]bool
	}
	endpointsByKey := map[string]*epInfo{}

	type svcRaw struct {
		Metadata struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"metadata"`
		Spec struct {
			Type     string            `json:"type"`
			Selector map[string]string `json:"selector"`
			Ports    []struct {
				Port     int    `json:"port"`
				NodePort int    `json:"nodePort"`
				Protocol string `json:"protocol"`
			} `json:"ports"`
		} `json:"spec"`
	}
	var rawServices []svcRaw

	type wlRaw struct {
		item     workloadItemJSON
		selector map[string]string
	}
	var rawWorkloads []wlRaw

	type podMeta struct {
		pod    TopoPod
		labels map[string]string
		owners []struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		}
	}
	var rawPods []podMeta

	for _, raw := range list.Items {
		var head struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(raw, &head) != nil {
			continue
		}
		switch head.Kind {
		case "Ingress":
			var item struct {
				Metadata struct {
					Name      string `json:"name"`
					Namespace string `json:"namespace"`
				} `json:"metadata"`
				Spec struct {
					DefaultBackend *struct {
						Service *struct {
							Name string `json:"name"`
						} `json:"service"`
					} `json:"defaultBackend"`
					Rules []struct {
						Host string `json:"host"`
						HTTP *struct {
							Paths []struct {
								Backend struct {
									Service *struct {
										Name string `json:"name"`
									} `json:"service"`
								} `json:"backend"`
							} `json:"paths"`
						} `json:"http"`
					} `json:"rules"`
				} `json:"spec"`
			}
			if json.Unmarshal(raw, &item) != nil {
				continue
			}
			hosts := []string{}
			svcs := []string{}
			seenSvc := map[string]bool{}
			addSvc := func(name string) {
				if name != "" && !seenSvc[name] {
					seenSvc[name] = true
					svcs = append(svcs, name)
				}
			}
			if item.Spec.DefaultBackend != nil && item.Spec.DefaultBackend.Service != nil {
				addSvc(item.Spec.DefaultBackend.Service.Name)
			}
			for _, rule := range item.Spec.Rules {
				if rule.Host != "" {
					hosts = append(hosts, rule.Host)
				}
				if rule.HTTP != nil {
					for _, p := range rule.HTTP.Paths {
						if p.Backend.Service != nil {
							addSvc(p.Backend.Service.Name)
						}
					}
				}
			}
			sort.Strings(svcs)
			out.Ingresses = append(out.Ingresses, TopoIngress{
				Name:      item.Metadata.Name,
				Namespace: item.Metadata.Namespace,
				Hosts:     hosts,
				Services:  svcs,
			})

		case "Service":
			var item svcRaw
			if json.Unmarshal(raw, &item) == nil {
				rawServices = append(rawServices, item)
			}

		case "Endpoints":
			var item struct {
				Metadata struct {
					Name      string `json:"name"`
					Namespace string `json:"namespace"`
				} `json:"metadata"`
				Subsets []struct {
					Addresses []struct {
						TargetRef *struct {
							Kind string `json:"kind"`
							Name string `json:"name"`
						} `json:"targetRef"`
					} `json:"addresses"`
					NotReadyAddresses []struct {
						TargetRef *struct {
							Kind string `json:"kind"`
							Name string `json:"name"`
						} `json:"targetRef"`
					} `json:"notReadyAddresses"`
				} `json:"subsets"`
			}
			if json.Unmarshal(raw, &item) != nil {
				continue
			}
			info := &epInfo{pods: map[string]bool{}}
			for _, sub := range item.Subsets {
				info.ready += len(sub.Addresses)
				info.notReady += len(sub.NotReadyAddresses)
				for _, a := range sub.Addresses {
					if a.TargetRef != nil && a.TargetRef.Kind == "Pod" && a.TargetRef.Name != "" {
						info.pods[a.TargetRef.Name] = true
					}
				}
				for _, a := range sub.NotReadyAddresses {
					if a.TargetRef != nil && a.TargetRef.Kind == "Pod" && a.TargetRef.Name != "" {
						info.pods[a.TargetRef.Name] = true
					}
				}
			}
			endpointsByKey[item.Metadata.Namespace+"/"+item.Metadata.Name] = info

		case "Deployment", "StatefulSet", "DaemonSet":
			var item workloadItemJSON
			if json.Unmarshal(raw, &item) != nil {
				continue
			}
			var sel struct {
				Spec struct {
					Selector struct {
						MatchLabels map[string]string `json:"matchLabels"`
					} `json:"selector"`
				} `json:"spec"`
			}
			_ = json.Unmarshal(raw, &sel)
			rawWorkloads = append(rawWorkloads, wlRaw{item: item, selector: sel.Spec.Selector.MatchLabels})

		case "Pod":
			var item podItemJSON
			if json.Unmarshal(raw, &item) != nil {
				continue
			}
			var extra struct {
				Metadata struct {
					Labels          map[string]string `json:"labels"`
					OwnerReferences []struct {
						Kind string `json:"kind"`
						Name string `json:"name"`
					} `json:"ownerReferences"`
				} `json:"metadata"`
				Spec struct {
					Volumes []struct {
						PVC *struct {
							ClaimName string `json:"claimName"`
						} `json:"persistentVolumeClaim"`
					} `json:"volumes"`
				} `json:"spec"`
			}
			_ = json.Unmarshal(raw, &extra)
			p := parsePodItem(item, nil)
			claims := []string{}
			seenClaim := map[string]bool{}
			for _, v := range extra.Spec.Volumes {
				if v.PVC != nil && v.PVC.ClaimName != "" && !seenClaim[v.PVC.ClaimName] {
					seenClaim[v.PVC.ClaimName] = true
					claims = append(claims, v.PVC.ClaimName)
				}
			}
			sort.Strings(claims)
			tp := TopoPod{
				Name:      p.Name,
				Namespace: p.Namespace,
				Status:    p.Status,
				Ready:     p.Ready,
				Node:      p.Node,
				IP:        p.IP,
				Claims:    claims,
			}
			out.Pods = append(out.Pods, tp)
			rawPods = append(rawPods, podMeta{pod: tp, labels: extra.Metadata.Labels, owners: extra.Metadata.OwnerReferences})

		case "PersistentVolumeClaim":
			var item struct {
				Metadata struct {
					Name      string `json:"name"`
					Namespace string `json:"namespace"`
				} `json:"metadata"`
				Spec struct {
					StorageClassName string `json:"storageClassName"`
					Resources        struct {
						Requests struct {
							Storage string `json:"storage"`
						} `json:"requests"`
					} `json:"resources"`
				} `json:"spec"`
				Status struct {
					Phase    string `json:"phase"`
					Capacity struct {
						Storage string `json:"storage"`
					} `json:"capacity"`
				} `json:"status"`
			}
			if json.Unmarshal(raw, &item) != nil {
				continue
			}
			size := item.Status.Capacity.Storage
			if size == "" {
				size = item.Spec.Resources.Requests.Storage
			}
			out.Claims = append(out.Claims, TopoClaim{
				Name:         item.Metadata.Name,
				Namespace:    item.Metadata.Namespace,
				Status:       item.Status.Phase,
				Size:         size,
				StorageClass: item.Spec.StorageClassName,
			})
		}
	}

	// Build Services with endpoint counts and matched pods.
	for _, item := range rawServices {
		ports := make([]string, 0, len(item.Spec.Ports))
		for _, p := range item.Spec.Ports {
			proto := p.Protocol
			if proto == "" {
				proto = "TCP"
			}
			if p.NodePort > 0 {
				ports = append(ports, fmt.Sprintf("%d:%d/%s", p.Port, p.NodePort, proto))
			} else {
				ports = append(ports, strconv.Itoa(p.Port)+"/"+proto)
			}
		}
		podSet := map[string]bool{}
		readyEp, notReadyEp := 0, 0
		if info := endpointsByKey[item.Metadata.Namespace+"/"+item.Metadata.Name]; info != nil {
			readyEp, notReadyEp = info.ready, info.notReady
			for pn := range info.pods {
				podSet[pn] = true
			}
		}
		if len(podSet) == 0 && len(item.Spec.Selector) > 0 {
			for _, pm := range rawPods {
				if pm.pod.Namespace == item.Metadata.Namespace && labelsMatch(item.Spec.Selector, pm.labels) {
					podSet[pm.pod.Name] = true
				}
			}
		}
		pods := sortedSetKeys(podSet)
		out.Services = append(out.Services, TopoService{
			Name:              item.Metadata.Name,
			Namespace:         item.Metadata.Namespace,
			Type:              item.Spec.Type,
			Ports:             ports,
			ReadyEndpoints:    readyEp,
			NotReadyEndpoints: notReadyEp,
			Pods:              pods,
		})
	}

	// Build Workloads with matched pods.
	for _, rw := range rawWorkloads {
		w := parseWorkloadItem(rw.item)
		podSet := map[string]bool{}
		for _, pm := range rawPods {
			if pm.pod.Namespace != w.Namespace {
				continue
			}
			matched := false
			for _, ref := range pm.owners {
				switch w.Kind {
				case "deployment":
					if ref.Kind == "ReplicaSet" && strings.HasPrefix(ref.Name, w.Name+"-") {
						matched = true
					}
				case "statefulset":
					if ref.Kind == "StatefulSet" && ref.Name == w.Name {
						matched = true
					}
				case "daemonset":
					if ref.Kind == "DaemonSet" && ref.Name == w.Name {
						matched = true
					}
				}
			}
			if !matched && len(rw.selector) > 0 && labelsMatch(rw.selector, pm.labels) {
				matched = true
			}
			if matched {
				podSet[pm.pod.Name] = true
			}
		}
		out.Workloads = append(out.Workloads, TopoWorkload{
			Kind:      w.Kind,
			Name:      w.Name,
			Namespace: w.Namespace,
			Ready:     w.Ready,
			Desired:   w.Desired,
			Pods:      sortedSetKeys(podSet),
		})
	}

	sort.Slice(out.Ingresses, func(i, j int) bool {
		return topoLess(out.Ingresses[i].Namespace, out.Ingresses[i].Name, out.Ingresses[j].Namespace, out.Ingresses[j].Name)
	})
	sort.Slice(out.Services, func(i, j int) bool {
		return topoLess(out.Services[i].Namespace, out.Services[i].Name, out.Services[j].Namespace, out.Services[j].Name)
	})
	sort.Slice(out.Workloads, func(i, j int) bool {
		if out.Workloads[i].Namespace != out.Workloads[j].Namespace {
			return out.Workloads[i].Namespace < out.Workloads[j].Namespace
		}
		if out.Workloads[i].Name != out.Workloads[j].Name {
			return out.Workloads[i].Name < out.Workloads[j].Name
		}
		return out.Workloads[i].Kind < out.Workloads[j].Kind
	})
	sort.Slice(out.Pods, func(i, j int) bool {
		return topoLess(out.Pods[i].Namespace, out.Pods[i].Name, out.Pods[j].Namespace, out.Pods[j].Name)
	})
	sort.Slice(out.Claims, func(i, j int) bool {
		return topoLess(out.Claims[i].Namespace, out.Claims[i].Name, out.Claims[j].Namespace, out.Claims[j].Name)
	})

	return out, nil
}

func topoLess(nsA, nameA, nsB, nameB string) bool {
	if nsA != nsB {
		return nsA < nsB
	}
	return nameA < nameB
}

func labelsMatch(selector, labels map[string]string) bool {
	if len(selector) == 0 {
		return false
	}
	for k, v := range selector {
		if labels[k] != v {
			return false
		}
	}
	return true
}

func sortedSetKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
