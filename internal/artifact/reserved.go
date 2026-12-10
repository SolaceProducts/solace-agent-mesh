// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package artifact

import (
	"fmt"
	"path"
	"strings"
)

const ReservedKeyPrefix = "_sam"

func CheckReservedAppName(name string) error {
	if SanitizeFilename(name) == ReservedKeyPrefix ||
		strings.HasPrefix(name, ReservedKeyPrefix+"/") ||
		strings.HasPrefix(strings.TrimLeft(path.Clean(name), "/"), ReservedKeyPrefix+"/") {
		return fmt.Errorf("name %q is reserved: artifact keys under %q/ belong to SAM's own objects in the artifact store", name, ReservedKeyPrefix)
	}
	return nil
}
