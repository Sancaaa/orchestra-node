package k3s

import (
	"sort"
	"strconv"
)

// Services lists the Services of a namespace, or of all of them.
func (m *Manager) Services(cmds *Commands, namespace string) ([]Service, error) {
	nsArgs, err := namespaceArgs(namespace)
	if err != nil {
		return nil, err
	}

	var list struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				Namespace         string `json:"namespace"`
				CreationTimestamp string `json:"creationTimestamp"`
			} `json:"metadata"`
			Spec struct {
				Type        string   `json:"type"`
				ClusterIP   string   `json:"clusterIP"`
				ExternalIPs []string `json:"externalIPs"`
				Ports       []struct {
					Port     int    `json:"port"`
					NodePort int    `json:"nodePort"`
					Protocol string `json:"protocol"`
				} `json:"ports"`
			} `json:"spec"`
			Status struct {
				LoadBalancer struct {
					Ingress []struct {
						IP       string `json:"ip"`
						Hostname string `json:"hostname"`
					} `json:"ingress"`
				} `json:"loadBalancer"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := m.kubectlJSON(cmds, &list, append([]string{"get", "services"}, nsArgs...)...); err != nil {
		return nil, err
	}

	services := []Service{}
	for _, item := range list.Items {
		svc := Service{
			Name:      item.Metadata.Name,
			Namespace: item.Metadata.Namespace,
			Type:      item.Spec.Type,
			ClusterIP: item.Spec.ClusterIP,
			Created:   item.Metadata.CreationTimestamp,
			External:  append([]string{}, item.Spec.ExternalIPs...),
			Ports:     []string{}, // empty, not nil: see Pods
		}
		for _, in := range item.Status.LoadBalancer.Ingress {
			if in.IP != "" {
				svc.External = append(svc.External, in.IP)
			} else if in.Hostname != "" {
				svc.External = append(svc.External, in.Hostname)
			}
		}
		for _, p := range item.Spec.Ports {
			text := strconv.Itoa(p.Port)
			if p.NodePort > 0 {
				text += ":" + strconv.Itoa(p.NodePort)
			}
			svc.Ports = append(svc.Ports, text+"/"+p.Protocol)
		}
		services = append(services, svc)
	}
	sort.Slice(services, func(i, j int) bool {
		if services[i].Namespace != services[j].Namespace {
			return services[i].Namespace < services[j].Namespace
		}
		return services[i].Name < services[j].Name
	})
	return services, nil
}

// Ingresses lists the Ingresses of a namespace, or of all of them.
func (m *Manager) Ingresses(cmds *Commands, namespace string) ([]Ingress, error) {
	nsArgs, err := namespaceArgs(namespace)
	if err != nil {
		return nil, err
	}

	var list struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				Namespace         string `json:"namespace"`
				CreationTimestamp string `json:"creationTimestamp"`
			} `json:"metadata"`
			Spec struct {
				IngressClassName string `json:"ingressClassName"`
				Rules            []struct {
					Host string `json:"host"`
				} `json:"rules"`
			} `json:"spec"`
			Status struct {
				LoadBalancer struct {
					Ingress []struct {
						IP       string `json:"ip"`
						Hostname string `json:"hostname"`
					} `json:"ingress"`
				} `json:"loadBalancer"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := m.kubectlJSON(cmds, &list, append([]string{"get", "ingresses"}, nsArgs...)...); err != nil {
		return nil, err
	}

	ingresses := []Ingress{}
	for _, item := range list.Items {
		ing := Ingress{
			Name:      item.Metadata.Name,
			Namespace: item.Metadata.Namespace,
			Class:     item.Spec.IngressClassName,
			Created:   item.Metadata.CreationTimestamp,
			Hosts:     []string{}, // empty, not nil: see Pods
			Addresses: []string{},
		}
		for _, r := range item.Spec.Rules {
			if r.Host != "" {
				ing.Hosts = append(ing.Hosts, r.Host)
			}
		}
		for _, in := range item.Status.LoadBalancer.Ingress {
			if in.IP != "" {
				ing.Addresses = append(ing.Addresses, in.IP)
			} else if in.Hostname != "" {
				ing.Addresses = append(ing.Addresses, in.Hostname)
			}
		}
		ingresses = append(ingresses, ing)
	}
	sort.Slice(ingresses, func(i, j int) bool {
		if ingresses[i].Namespace != ingresses[j].Namespace {
			return ingresses[i].Namespace < ingresses[j].Namespace
		}
		return ingresses[i].Name < ingresses[j].Name
	})
	return ingresses, nil
}
