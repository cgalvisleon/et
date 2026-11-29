package ia

import (
	"github.com/cgalvisleon/et/csv"
)

/**
* csvTable: The table of a CSV file (its first non-empty row is the header), named name
* @param name string, data []byte
* @return []Table, error
**/
func csvTable(name string, data []byte) ([]Table, error) {
	reader, err := csv.ReadCsv(data, 0)
	if err != nil {
		return nil, err
	}

	rows, err := reader.GetRows()
	if err != nil {
		return nil, err
	}

	table, ok := tableOf(name, rows)
	if !ok {
		return []Table{}, nil
	}

	return []Table{table}, nil
}
