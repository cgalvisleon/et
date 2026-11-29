package ia

import (
	"bytes"

	"github.com/xuri/excelize/v2"
)

/**
* xlsxTables: The tables of an Excel workbook, one per non-empty sheet (its first non-empty row is the header)
* @param data []byte
* @return []Table, error
**/
func xlsxTables(data []byte) ([]Table, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer f.Close()

	result := []Table{}
	for _, name := range f.GetSheetList() {
		rows, err := f.GetRows(name)
		if err != nil {
			return nil, err
		}

		if table, ok := tableOf(name, rows); ok {
			result = append(result, table)
		}
	}

	return result, nil
}
