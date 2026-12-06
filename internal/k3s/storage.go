package k3s

import "sort"

// Storage lists PersistentVolumeClaims (what a pod asks for) and
// PersistentVolumes (what it got), roadmap day 25. A claim that stays Pending is
// one of the classic reasons for a pod that stays Pending.
func (m *Manager) Storage(cmds *Commands, namespace string) (Storage, error) {
	nsArgs, err := namespaceArgs(namespace)
	if err != nil {
		return Storage{}, err
	}

	var claims struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				Namespace         string `json:"namespace"`
				CreationTimestamp string `json:"creationTimestamp"`
			} `json:"metadata"`
			Spec struct {
				StorageClassName string   `json:"storageClassName"`
				VolumeName       string   `json:"volumeName"`
				AccessModes      []string `json:"accessModes"`
				Resources        struct {
					Requests map[string]string `json:"requests"`
				} `json:"resources"`
			} `json:"spec"`
			Status struct {
				Phase    string            `json:"phase"`
				Capacity map[string]string `json:"capacity"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := m.kubectlJSON(cmds, &claims, append([]string{"get", "pvc"}, nsArgs...)...); err != nil {
		return Storage{}, err
	}

	var volumes struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				CreationTimestamp string `json:"creationTimestamp"`
			} `json:"metadata"`
			Spec struct {
				Capacity                      map[string]string `json:"capacity"`
				StorageClassName              string            `json:"storageClassName"`
				PersistentVolumeReclaimPolicy string            `json:"persistentVolumeReclaimPolicy"`
				ClaimRef                      *struct {
					Name      string `json:"name"`
					Namespace string `json:"namespace"`
				} `json:"claimRef"`
			} `json:"spec"`
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := m.kubectlJSON(cmds, &volumes, "get", "pv"); err != nil {
		return Storage{}, err
	}

	// Which pods use each claim. Not something kubectl shows in one command, and the
	// first thing to know before deleting a claim.
	var pods struct {
		Items []struct {
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
			Spec struct {
				Volumes []struct {
					PersistentVolumeClaim *struct {
						ClaimName string `json:"claimName"`
					} `json:"persistentVolumeClaim"`
				} `json:"volumes"`
			} `json:"spec"`
		} `json:"items"`
	}
	usedBy := map[string][]string{}
	if err := m.kubectlJSON(cmds, &pods, append([]string{"get", "pods"}, nsArgs...)...); err == nil {
		for _, pod := range pods.Items {
			for _, v := range pod.Spec.Volumes {
				if v.PersistentVolumeClaim != nil {
					key := pod.Metadata.Namespace + "/" + v.PersistentVolumeClaim.ClaimName
					usedBy[key] = append(usedBy[key], pod.Metadata.Name)
				}
			}
		}
	}

	result := Storage{Claims: []Claim{}, Volumes: []Volume{}}
	for _, item := range claims.Items {
		size := item.Status.Capacity["storage"]
		if size == "" {
			size = item.Spec.Resources.Requests["storage"] // not bound yet: what was asked for
		}
		used := usedBy[item.Metadata.Namespace+"/"+item.Metadata.Name]
		sort.Strings(used)
		if used == nil {
			used = []string{}
		}
		modes := item.Spec.AccessModes
		if modes == nil {
			modes = []string{}
		}
		result.Claims = append(result.Claims, Claim{
			Name: item.Metadata.Name, Namespace: item.Metadata.Namespace, Status: item.Status.Phase,
			Size: size, StorageClass: item.Spec.StorageClassName, Volume: item.Spec.VolumeName,
			AccessModes: modes, UsedBy: used, Created: item.Metadata.CreationTimestamp,
		})
	}
	for _, item := range volumes.Items {
		v := Volume{
			Name: item.Metadata.Name, Size: item.Spec.Capacity["storage"], Status: item.Status.Phase,
			StorageClass: item.Spec.StorageClassName, ReclaimPolicy: item.Spec.PersistentVolumeReclaimPolicy,
			Created: item.Metadata.CreationTimestamp,
		}
		if ref := item.Spec.ClaimRef; ref != nil {
			v.Claim = ref.Namespace + "/" + ref.Name
		}
		result.Volumes = append(result.Volumes, v)
	}
	return result, nil
}

// DeleteClaim deletes a PersistentVolumeClaim. With local-path, whose reclaim
// policy is Delete, the data on the node goes with it.
func (m *Manager) DeleteClaim(cmds *Commands, namespace, name string) (string, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return "", errInvalidName
	}
	return m.kubectl(cmds, "delete", "pvc", name, "-n", namespace, "--wait=false")
}
