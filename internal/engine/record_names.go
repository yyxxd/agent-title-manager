package engine

import "context"

type RecordIdentity struct {
	Agent, OrcaID, Kind string
}

type RecordName struct {
	Kind, Name string
}

type RecordNameReader func(context.Context, []RecordIdentity) map[string]RecordName

func RecordIdentities(result any) []RecordIdentity {
	if list, ok := result.(registryList); ok {
		keys := make([]RecordIdentity, 0, len(list.Items))
		for _, item := range list.Items {
			if item.orcaID != "" {
				keys = append(keys, RecordIdentity{item.Agent, item.orcaID, item.Kind})
			}
		}
		return keys
	}
	if detail, ok := result.(registryDetail); ok && detail.Session.orcaID != "" {
		item := detail.Session
		return []RecordIdentity{{item.Agent, item.orcaID, item.Kind}}
	}
	list, ok := result.(recordList)
	if !ok {
		return nil
	}
	keys := make([]RecordIdentity, 0, len(list.Items))
	for _, item := range list.Items {
		if item.orcaID != "" {
			keys = append(keys, RecordIdentity{item.Agent, item.orcaID, item.Kind})
		}
	}
	return keys
}

// AttachCachedRecordNames applies an already available in-memory snapshot.
func AttachCachedRecordNames(result any, names map[string]RecordName) any {
	switch records := result.(type) {
	case registryList:
		for n := range records.Items {
			attachRegistryName(&records.Items[n], names)
		}
		return records
	case registryDetail:
		attachRegistryName(&records.Session, names)
		return records
	}
	list, ok := result.(recordList)
	if !ok || len(names) == 0 {
		return result
	}
	for j := range list.Items {
		item := &list.Items[j]
		if label, ok := names[item.orcaID]; ok {
			item.Kind, item.IdentityName = label.Kind, label.Name
		}
	}
	return list
}

func attachRegistryName(item *registryRecord, names map[string]RecordName) {
	if label, ok := names[item.orcaID]; ok {
		item.Kind, item.IdentityName = label.Kind, label.Name
	}
}
