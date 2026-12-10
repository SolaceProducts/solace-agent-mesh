// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import "github.com/SolaceProducts/solace-agent-mesh/internal/apidoc"

func (ModelCatalogEntryResponse) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: "ModelCatalogEntryResponse is what the bundled table of public list prices and context windows holds for one model.",
		Fields: map[string]apidoc.Field{
			"DataAsOf":       {Doc: "DataAsOf is when the table's data was collected; it is empty when the table carries no date."},
			"CatalogModelID": {Doc: "CatalogModelID names the matched table entry as provider table, a slash, and the model id."},
			"Pricing":        {Doc: "Pricing holds the list prices in USD per 1,000,000 tokens; it is null when the table has no prices for the model."},
			"MaxInputTokens": {Doc: "MaxInputTokens is the model's input limit, or its context window when the table lists no input limit; it is null when the table has neither."},
		},
	}
}
