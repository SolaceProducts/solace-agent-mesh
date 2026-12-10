// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package apiv2

import "github.com/SolaceProducts/solace-agent-mesh/internal/apidoc"

func (usageExportRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: "usageExportRequest selects the UTC days an export covers.",
		Fields: map[string]apidoc.Field{
			"StartDate": {Doc: "StartDate is the first UTC day exported, as YYYY-MM-DD."},
			"EndDate":   {Doc: "EndDate is the last UTC day exported, included, as YYYY-MM-DD."},
		},
	}
}
