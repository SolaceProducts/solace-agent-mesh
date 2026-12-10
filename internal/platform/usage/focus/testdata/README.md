# internal/platform/usage/focus testdata

## focus-1.4-cost-and-usage-columns.csv

The FOCUS 1.4 Cost and Usage columns that the conformance tests in
`focus_test.go` check the writer against: the header must hold every column
listed here and then only `x_` extension columns, a usage row must fill the
columns FOCUS requires of it, and every value must have its column's format
and, where the spec lists them, one of its allowed values.

It is a hand copy of `model-1.4.json`, an asset of the
[FOCUS v1.4 release](https://github.com/FinOps-Open-Cost-and-Usage-Spec/FOCUS_Spec/releases/tag/v1.4)
(tag `v1.4`, commit `f1eeb30a78f7c141ef1237d589355296a2761c1c`), reduced to the
Cost and Usage dataset. One row per column in that dataset:

| CSV column       | Taken from the column's entry in `model-1.4.json`                   |
| ---------------- | ------------------------------------------------------------------- |
| `column`         | its column id                                                       |
| `feature_level`  | its feature level: Mandatory, Recommended, Conditional or Optional  |
| `format`         | its data type: string, decimal, datetime, currency, unit, keyvalue or json                 |
| `allowed_values` | its allowed values, separated by `\|`; empty when the spec has none |

Refresh it by hand when the FOCUS version the writer targets changes: take the
new release's `model-<version>.json`, rebuild the rows the same way, rename the
file, and update `specColumnsFile`, `specColumnsSource` and `focus.Version`.

The FOCUS specification is © Joint Development Foundation Projects, LLC, FinOps
Open Cost and Usage Specification (FOCUS) Series and its contributors, and is
licensed under
[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/legalcode). This file
is adapted from it: the column list and its metadata are reduced to four fields.
