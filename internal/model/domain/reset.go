package domain

// PlanCatalogReset is an owner's catalog after a reset (old
// model_repo.go Reset): the defaults in default order, where an existing
// model with a default's client key keeps its id, bindings and priority
// and takes the default's name, description, context window and
// capabilities; then the
// existing non-default models that carry routing, in their order. The
// other existing models are dropped. Models in keep with version 0 are new.
func PlanCatalogReset(existing, defaults []*CatalogModel) (keep, drop []*CatalogModel, err error) {
	byKey := make(map[string]*CatalogModel, len(existing))
	for _, e := range existing {
		byKey[e.clientKey] = e
	}
	isDefault := make(map[string]bool, len(defaults))
	for _, d := range defaults {
		isDefault[d.clientKey] = true
		e, ok := byKey[d.clientKey]
		if !ok {
			keep = append(keep, d)
			continue
		}
		if e.name != d.name || e.desc != d.desc || e.compaction != d.compaction ||
			e.compactionMode != d.compactionMode || e.referenceModel != d.referenceModel || e.instructions != d.instructions ||
			e.userCreated {
			e.name, e.desc, e.compaction = d.name, d.desc, d.compaction
			e.compactionMode, e.referenceModel, e.instructions = d.compactionMode, d.referenceModel, d.instructions
			e.userCreated = false
			e.record()
		}
		if err := e.SetCapabilities(d.caps); err != nil {
			return nil, nil, err
		}
		keep = append(keep, e)
	}
	for _, e := range existing {
		switch {
		case isDefault[e.clientKey]:
		case e.Routed():
			keep = append(keep, e)
		default:
			drop = append(drop, e)
		}
	}
	return keep, drop, nil
}
