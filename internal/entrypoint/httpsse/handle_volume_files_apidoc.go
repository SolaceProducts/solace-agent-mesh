// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import "github.com/SolaceProducts/solace-agent-mesh/internal/apidoc"

func (VolumeFileResponse) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: "VolumeFileResponse describes a file from the latest successful save.",
		Fields: map[string]apidoc.Field{
			"Path":      {Doc: "path is the volume-relative file path. Parent segments identify its folders."},
			"SizeBytes": {Doc: "sizeBytes is the saved file size in bytes."},
			"UpdatedAt": {Doc: "updatedAt is when Agent Mesh saved the file's current contents or permissions. It is null for a file saved by a version of Agent Mesh that did not record this time."},
		},
	}
}
