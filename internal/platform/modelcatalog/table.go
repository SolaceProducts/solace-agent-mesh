// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package modelcatalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed modelsdev/table.json
var bundledTable []byte

func DecodeTable(encoded []byte) (Table, error) {
	var table Table
	if err := json.Unmarshal(encoded, &table); err != nil {
		return Table{}, fmt.Errorf("decode model catalog table: %w", err)
	}
	return table, nil
}

func EncodeTable(table Table) ([]byte, error) {
	encoded, err := json.MarshalIndent(table, "", " ")
	if err != nil {
		return nil, fmt.Errorf("encode model catalog table: %w", err)
	}
	return append(encoded, '\n'), nil
}

func BundledTable() (Table, error) {
	return DecodeTable(bundledTable)
}
