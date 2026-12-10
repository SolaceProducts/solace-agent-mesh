// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import "github.com/SolaceProducts/solace-agent-mesh/internal/apidoc"

func (Volume) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `Volume is a folder on the Agent Mesh's disk that agents read and write files in across tasks.`,
		Fields: map[string]apidoc.Field{
			"ID":             {Doc: `ID is the volume's id, vol- followed by letters, digits, hyphens or underscores.`},
			"Type":           {Doc: `Type is always "volume".`},
			"Name":           {Doc: `Name is the volume's name.`},
			"Description":    {Doc: `Description says what the volume holds. Null when it has none.`},
			"OwnerID":        {Doc: `OwnerID is the user who owns the volume, which is always the caller.`},
			"CreatorType":    {Doc: `CreatorType is human for a volume a person created and agent for a volume an agent created for a task.`},
			"CreatorName":    {Doc: `CreatorName is the user who created the volume, or the name of the agent that did.`},
			"Kind":           {Doc: `Kind is managed for a volume whose files the Agent Mesh keeps, and linked for a volume that is a directory on the host.`},
			"LinkedPath":     {Doc: `LinkedPath is the host directory a linked volume is. Null for a managed volume.`},
			"Browsable":      {Doc: `Browsable is true when the volume's saved files can be listed and downloaded. It is false for a linked volume and for a volume the deployment does not keep in the object store, whose files requests fail with 409.`},
			"SizeBytes":      {Doc: `SizeBytes is how much disk a managed volume's files take, as last measured. Null for a linked volume.`},
			"TTLSeconds":     {Doc: `TTLSeconds is how long after it was created the volume is deleted. Null for a volume that never expires.`},
			"ExpiresTime":    {Doc: `ExpiresTime is when the volume is deleted. Null for a volume that never expires.`},
			"LastAccessTime": {Doc: `LastAccessTime is when an agent last used the volume.`},
			"CreatedTime":    {Doc: `CreatedTime is when the volume was created.`},
			"WriteLock":      {Doc: `WriteLock says who is writing to the volume. Null when nobody is.`},
		},
	}
}

func (VolumeWriteLock) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `VolumeWriteLock is the hold one writer has on a volume while it writes.`,
		Fields: map[string]apidoc.Field{
			"Holder":        {Doc: `Holder names who holds the lock, such as the agent that is writing.`},
			"AcquiredTime":  {Doc: `AcquiredTime is when the lock was taken.`},
			"MaxExpiryTime": {Doc: `MaxExpiryTime is when the lock lapses if it is not released first.`},
		},
	}
}

func (VolumeUsage) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `VolumeUsage is how much of the volume quota the caller uses.`,
		Fields: map[string]apidoc.Field{
			"UsedBytes":            {Doc: `UsedBytes is how much disk the caller's managed volumes take.`},
			"LimitBytes":           {Doc: `LimitBytes is the most disk the caller's managed volumes may take. 0 means no limit.`},
			"VolumeCount":          {Doc: `VolumeCount is how many volumes the caller has.`},
			"ManagedCount":         {Doc: `ManagedCount is how many of them are managed.`},
			"LinkedCount":          {Doc: `LinkedCount is how many of them are linked.`},
			"HostPathsAllowed":     {Doc: `HostPathsAllowed is true when the deployment allows host-path volumes, so the caller can create a volume with copyFromPath.`},
			"LinkedVolumesAllowed": {Doc: `LinkedVolumesAllowed is true when the caller can create a volume with linkedPath: the deployment allows host-path volumes, keeps volumes on local disk rather than in object storage, and has a host mount scope whenever linked volumes need one.`},
		},
	}
}

func (ListVolumesRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ListVolumesRequest selects a page of the caller's volumes.`,
		Fields: map[string]apidoc.Field{
			"Page":        {Doc: `Page is the pageNumber (1-based, default 1) and pageSize (1–100, default 20) query parameters.`},
			"CreatorType": {Doc: `CreatorType keeps the volumes a person (human) or an agent (agent) created. Any other value fails with 422.`},
			"SessionID":   {Doc: `SessionID keeps the volumes used in one of the caller's sessions.`},
		},
	}
}

func (CreateVolumeRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `CreateVolumeRequest creates a volume owned by the caller.`,
		Fields: map[string]apidoc.Field{
			"Name":         {Doc: `Name is the volume's name. An empty name fails with 422.`},
			"Description":  {Doc: `Description says what the volume holds.`},
			"TTLSeconds":   {Doc: `TTLSeconds is how long after it is created the volume is deleted, from 1 to 9223372036 seconds. Leave it out for a volume that never expires.`},
			"LinkedPath":   {Doc: `LinkedPath links an existing host directory as the volume. Use an absolute path to a directory that is not a symlink. The request fails with 422 if copyFromPath is also set, host-path volumes are disabled, volumes are kept in object storage, or the path is invalid or outside a required host mount scope.`},
			"CopyFromPath": {Doc: `CopyFromPath starts a managed volume from a copy of an existing host directory. Use an absolute path to a directory that is not a symlink. The request fails with 422 if linkedPath is also set, host-path volumes are disabled, or the path is invalid, and when volumes are kept in object storage, if the directory is past the volume caps or holds symlinks or special files.`},
		},
	}
}

func (VolumeRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `VolumeRequest names one of the caller's volumes.`,
		Fields: map[string]apidoc.Field{
			"ID": {Doc: `ID is the volume's id.`},
		},
	}
}

func (ListVolumeFilesRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: "ListVolumeFilesRequest identifies the volume and the page of saved files to list.",
		Fields: map[string]apidoc.Field{
			"ID":   {Doc: "id is the identifier of a volume the caller owns."},
			"Page": {Doc: "pageNumber and pageSize select a page of paths in ascending order."},
		},
	}
}

func (DownloadVolumeFileRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: "DownloadVolumeFileRequest identifies a file in the latest saved state of a volume.",
		Fields: map[string]apidoc.Field{
			"ID":   {Doc: "id is the identifier of a volume the caller owns."},
			"Path": {Doc: "path is the required volume-relative file path, with forward-slash separators."},
		},
	}
}

func (VolumeFile) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: "VolumeFile describes a file from the latest successful save.",
		Fields: map[string]apidoc.Field{
			"Path":        {Doc: "path is the volume-relative file path. Parent segments identify its folders."},
			"SizeBytes":   {Doc: "sizeBytes is the saved file size in bytes."},
			"UpdatedTime": {Doc: "updatedTime is when Agent Mesh saved the file's current contents or permissions. It is null for a file saved by a version of Agent Mesh that did not record this time."},
		},
	}
}
