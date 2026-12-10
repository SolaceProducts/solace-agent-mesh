// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import (
	"context"
	"net/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

var volumesTag = apicontract.Tag{
	Name: "Chat Volumes", Group: tagGroup,
	Text: "Create, read and delete the caller's volumes, the folders agents read and write files in across tasks. Every route reaches only the caller's own volumes: another user's volume answers 404 and is never listed. The routes are served only with the volumes feature on.",
}

const volumePath = "/volumes/{id}"

var volumeStoreErrors = []int{http.StatusServiceUnavailable}

const volumeStoreOutageText = " When the volume store cannot be reached the request fails with 503."

const volumeFileUnavailableText = volumeStoreOutageText + " If a newer version of Agent Mesh saved the volume, the request fails with 503 until the upgrade finishes."

type Volume struct {
	ID             string              `json:"id" example:"vol-3f2a9c1e5b7d4f60a1b2c3d4e5f60718"`
	Type           string              `json:"type" example:"volume"`
	Name           string              `json:"name" example:"Quarterly reports"`
	Description    *string             `json:"description" example:"Working files for the quarterly report."`
	OwnerID        string              `json:"ownerId" example:"jane.doe@example.com"`
	CreatorType    string              `json:"creatorType" example:"human"`
	CreatorName    string              `json:"creatorName" example:"jane.doe@example.com"`
	Kind           string              `json:"kind" example:"managed"`
	LinkedPath     *string             `json:"linkedPath" example:"/srv/shared/reports"`
	Browsable      bool                `json:"browsable" example:"true"`
	SizeBytes      *int64              `json:"sizeBytes" example:"1048576"`
	TTLSeconds     *int64              `json:"ttlSeconds" example:"86400"`
	ExpiresTime    apicontract.Instant `json:"expiresTime"`
	LastAccessTime apicontract.Instant `json:"lastAccessTime"`
	CreatedTime    apicontract.Instant `json:"createdTime"`
	WriteLock      *VolumeWriteLock    `json:"writeLock"`
}

type VolumeWriteLock struct {
	Holder        string              `json:"holder" example:"coder"`
	AcquiredTime  apicontract.Instant `json:"acquiredTime"`
	MaxExpiryTime apicontract.Instant `json:"maxExpiryTime"`
}

type VolumeUsage struct {
	UsedBytes            int64 `json:"usedBytes" example:"1048576"`
	LimitBytes           int64 `json:"limitBytes" example:"10737418240"`
	VolumeCount          int   `json:"volumeCount" example:"3"`
	ManagedCount         int   `json:"managedCount" example:"2"`
	LinkedCount          int   `json:"linkedCount" example:"1"`
	HostPathsAllowed     bool  `json:"hostPathsAllowed" example:"false"`
	LinkedVolumesAllowed bool  `json:"linkedVolumesAllowed" example:"false"`
}

type ListVolumesRequest struct {
	apicontract.StrictRequest
	Page        apicontract.Page `json:"-"`
	CreatorType string           `query:"creatorType" json:"-" example:"agent"`
	SessionID   string           `query:"sessionId" json:"-" example:"0190f5ee-1d2e-7f3a-9b4c-5d6e7f8a9b0c"`
}

type CreateVolumeRequest struct {
	Name         string  `json:"name" example:"Quarterly reports" validate:"required"`
	Description  *string `json:"description" example:"Working files for the quarterly report."`
	TTLSeconds   *int64  `json:"ttlSeconds" example:"86400" validate:"omitempty,min=1,max=9223372036"`
	LinkedPath   *string `json:"linkedPath" example:"/srv/shared/reports"`
	CopyFromPath *string `json:"copyFromPath" example:"/srv/templates/report"`
}

type VolumeRequest struct {
	apicontract.StrictRequest
	ID string `path:"id,pattern" pattern:"^vol-[a-zA-Z0-9_-]{1,64}$" json:"-" example:"vol-3f2a9c1e5b7d4f60a1b2c3d4e5f60718"`
}

type ListVolumeFilesRequest struct {
	VolumeRequest
	Page apicontract.Page `json:"-"`
}

type DownloadVolumeFileRequest struct {
	VolumeRequest
	Path string `query:"path" json:"-" example:"reports/summary.pdf"`
}

type VolumeFile struct {
	Path        string              `json:"path" example:"reports/summary.pdf"`
	SizeBytes   int64               `json:"sizeBytes" example:"1048576"`
	UpdatedTime apicontract.Instant `json:"updatedTime"`
}

func volumesUnavailable() error {
	return &apicontract.CallerError{Status: http.StatusServiceUnavailable, Message: "Volumes are not available on this gateway."}
}

func callIfVolumeService[Req, Resp any](fn func(context.Context, Req) (Resp, error)) func(context.Context, Req) (Resp, error) {
	if fn == nil {
		return func(context.Context, Req) (resp Resp, err error) { return resp, volumesUnavailable() }
	}
	return fn
}

func VolumeRoutes(deps Deps) []apicontract.Route {
	d := deps
	return []apicontract.Route{
		{Method: http.MethodGet, Path: "/volumes", Scope: rbac.ScopeVolumeRead, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatVolumes", Summary: "Get a list of volumes",
				Text:   "Returns one page of the caller's own volumes. Send creatorType (human or agent) to keep the volumes a person or an agent created, and sessionId to keep the volumes used in one session. Any other creatorType fails with 422." + volumeStoreOutageText,
				Errors: volumeStoreErrors, Tag: volumesTag},
			Handler: apicontract.Handle(callIfVolumeService(d.ListVolumes), "Unable to list volumes")},
		{Method: http.MethodPost, Path: "/volumes", Scope: rbac.ScopeVolumeCreate, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "createChatVolume", Summary: "Create a volume",
				Text:   "Creates a volume owned by the caller and returns it with a server-chosen id. Send linkedPath to link a host directory, or copyFromPath to start from a copy of one; the two fail together with 422, and either fails with 422 unless the deployment allows host-path volumes. linkedPath also fails with 422 when volumes are kept in object storage, and copyFromPath fails with 422 when the folder is past the volume caps or holds symlinks or special files. A volume that would take the caller past their quota fails with 422." + volumeStoreOutageText,
				Errors: volumeStoreErrors, Tag: volumesTag},
			Handler: apicontract.Handle(callIfVolumeService(d.CreateVolume), "Unable to create the volume")},
		{Method: http.MethodGet, Path: "/volumes/usage", Scope: rbac.ScopeVolumeRead, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "getChatVolumeUsage", Summary: "Get the volume usage of the caller",
				Text:   "Returns how much disk the caller's managed volumes use, the caller's quota, and how many managed and linked volumes the caller has. A linked volume counts in the totals but not toward the quota. hostPathsAllowed says whether the caller can create a volume from copyFromPath, and linkedVolumesAllowed whether the caller can create one from linkedPath." + volumeStoreOutageText,
				Errors: volumeStoreErrors, Tag: volumesTag},
			Handler: apicontract.Handle(callIfVolumeService(d.ReadVolumeUsage), "Unable to get the volume usage")},
		{Method: http.MethodGet, Path: volumePath, Scope: rbac.ScopeVolumeRead, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "getChatVolume", Summary: "Get a volume",
				Text:   "Returns one of the caller's own volumes. Another user's volume answers 404." + volumeStoreOutageText,
				Errors: volumeStoreErrors, Tag: volumesTag},
			Handler: apicontract.Handle(callIfVolumeService(d.GetVolume), "Unable to get the volume")},
		{Method: http.MethodGet, Path: volumePath + "/files", Scope: rbac.ScopeVolumeRead, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatVolumeFiles", Summary: "Get a list of files in a volume",
				Text:   "Returns one page of files from the latest successful save, sorted by path. Folder names are the parent segments of each path. The caller must own the volume and hold volume:*:read. Another user's volume answers 404. A volume whose browsable is false fails with 409." + volumeFileUnavailableText,
				Errors: []int{http.StatusNotFound, http.StatusConflict, http.StatusServiceUnavailable}, Tag: volumesTag},
			Handler: apicontract.Handle(callIfVolumeService(d.ListVolumeFiles), "Unable to list volume files")},
		{Method: http.MethodGet, Path: volumePath + "/files/download", Scope: rbac.ScopeVolumeRead, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "downloadChatVolumeFile", Summary: "Get a volume file as a download",
				Text:   "Streams the file at path from the latest successful save as an attachment. The caller must own the volume and hold volume:*:read. Another user's volume or a missing file answers 404. A missing or invalid relative path fails with 422. A volume whose browsable is false fails with 409. A file that exceeds the configured volume size limit fails with 413. HEAD fails with 405." + volumeFileUnavailableText,
				Errors: []int{http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusConflict, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity, http.StatusServiceUnavailable}, Tag: volumesTag},
			Handler: apicontract.Handle(callIfVolumeService(d.DownloadVolumeFile), "Unable to download the volume file")},
		{Method: http.MethodDelete, Path: volumePath, Scope: rbac.ScopeVolumeDelete, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "deleteChatVolume", Summary: "Delete a volume",
				Text:   "Deletes one of the caller's own volumes and the files in it. Another user's volume answers 404. A volume an agent is writing to answers 409 and is kept." + volumeStoreOutageText,
				Errors: []int{http.StatusConflict, http.StatusServiceUnavailable}, Tag: volumesTag},
			Handler: apicontract.Handle(callIfVolumeService(d.DeleteVolume), "Unable to delete the volume")},
	}
}
