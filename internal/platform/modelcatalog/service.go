// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package modelcatalog

type Service struct {
	catalog *catalog
}

func Bundled() (*Service, error) {
	table, err := BundledTable()
	if err != nil {
		return nil, err
	}
	return Of(table), nil
}

func Of(table Table) *Service {
	return &Service{catalog: catalogOf(table)}
}

func (s *Service) Lookup(provider, modelName string, decisionModel bool) (Entry, bool) {
	entry, ok := s.catalog.lookup(provider, modelName, decisionModel)
	if !ok {
		return Entry{}, false
	}
	entry.DataAsOf = s.catalog.dataAsOf
	return entry, true
}
