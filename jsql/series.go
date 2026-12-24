package jsql

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/timezone"
)

type Series struct {
	model  *Model
	schema string
}

/**
* defineSeries: Defines and initializes the series table of schema (tag, format, value) and returns its generator.
* @param db *DB, schema string
* @return *Series, error
**/
func defineSeries(db *DB, schema string) (*Series, error) {
	columns := []Column{
		{Name: CREATED_AT, TypeColumn: COLUMN, TypeData: et.DATETIME, Default: ""},
		{Name: UPDATED_AT, TypeColumn: COLUMN, TypeData: et.DATETIME, Default: ""},
		{Name: "tag", TypeColumn: COLUMN, TypeData: et.KEY, Default: ""},
		{Name: "format", TypeColumn: COLUMN, TypeData: et.TEXT, Default: ""},
		{Name: "value", TypeColumn: COLUMN, TypeData: et.INT, Default: ""},
	}

	def := Define{
		Schema:  schema,
		Name:    "series",
		Version: 1,
		Columns: columns,
		PrimaryKeys: []DefIndex{
			{Name: "tag", Sorted: true},
		},
		IdxField: IDX,
	}
	model, err := db.Define(def)
	if err != nil {
		return nil, err
	}

	model.BeforeInsert(func(tx *Tx, old, new et.Json) error {
		now := timezone.Now()
		new.Set(CREATED_AT, now)
		new.Set(UPDATED_AT, now)

		return nil
	}).
		BeforeUpdate(func(tx *Tx, old, new et.Json) error {
			now := timezone.Now()
			new.Set(UPDATED_AT, now)

			return nil
		})

	err = model.Init()
	if err != nil {
		return nil, err
	}

	return &Series{
		model:  model,
		schema: schema,
	}, nil
}

/**
* exists: Whether the series tag is defined.
* @param tag string
* @return bool, error
**/
func (s *Series) exists(tag string) (bool, error) {
	exists, err := s.model.
		Where(Eq("tag", tag)).
		Exists()
	if err != nil {
		return false, err
	}
	return exists, nil
}

/**
* newSeries: Creates the series tag with value 0 when it does not exist (format "%08d" by default); if another process
* creates it at the same time, the duplicate key is not an error
* @param tag, format string
* @return error
**/
func (s *Series) newSeries(tag, format string) error {
	exists, err := s.exists(tag)
	if err != nil {
		return err
	}

	if exists {
		return nil
	}

	if format == "" {
		format = "%08d"
	}

	_, err = s.model.
		Insert(et.Json{
			"tag":    tag,
			"format": format,
			"value":  0, // the first GenSerie returns 1
		}).
		Exec()
	if err == nil {
		return nil
	}

	// Another process created it between exists and the insert (services that start at the same time): not an error
	created, existsErr := s.exists(tag)
	if existsErr == nil && created {
		return nil
	}

	return err
}

/**
* setSeries: Creates or replaces the series tag with the given format and value.
* @param tag, format string, value int
* @return error
**/
func (s *Series) setSeries(tag string, format string, value int) error {
	if format == "" {
		format = "%08d"
	}
	_, err := s.model.
		Upsert(et.Json{
			"tag":    tag,
			"format": format,
			"value":  value,
		}).
		Where(Eq("tag", tag)).
		Exec()
	return err
}

/**
* getSeries: Returns the series tag (tag, format, value).
* @param tag string
* @return et.Item, error
**/
func (s *Series) getSeries(tag string) (et.Item, error) {
	result, err := s.model.
		Where(Eq("tag", tag)).
		One()
	if err != nil {
		return et.Item{}, err
	}
	return result, nil
}

/**
* deleteSeries: Deletes the series tag.
* @param tag string
* @return error
**/
func (s *Series) deleteSeries(tag string) error {
	_, err := s.model.
		Delete().
		Where(Eq("tag", tag)).
		Exec()
	if err != nil {
		return err
	}
	return nil
}

/**
* lockSeries: Locks the row of tag in tx (an update that changes nothing), so two increments never read the same value
* @param tx *Tx, tag string
* @return error
**/
func (s *Series) lockSeries(tx *Tx, tag string) error {
	query := fmt.Sprintf("UPDATE %s SET tag = tag WHERE tag = $1", s.model.Table)
	_, err := s.model.Db().SqlTx(tx, query, tag)
	return err
}

/**
* locked: Runs fn in tx with the row of tag locked; without tx, in a transaction of its own that it commits
* @param tx *Tx, tag string, fn func(tx *Tx) (et.Item, error)
* @return (et.Item, error)
**/
func (s *Series) locked(tx *Tx, tag string, fn func(tx *Tx) (et.Item, error)) (et.Item, error) {
	tx, own := getTx(tx)
	if err := s.lockSeries(tx, tag); err != nil {
		if own {
			tx.Rollback()
		}
		return et.Item{}, err
	}

	item, err := fn(tx)
	if !own {
		return item, err
	}
	if err != nil {
		tx.Rollback()
		return et.Item{}, err
	}
	if err := tx.Commit(); err != nil {
		return et.Item{}, err
	}
	return item, nil
}

/**
* genSerie: The next code of tag, formatted; in tx when given (inside a trigger, its TX)
* @param tx *Tx, tag string
* @return (string, error)
**/
func (s *Series) genSerie(tx *Tx, tag string) (string, error) {
	item, err := s.locked(tx, tag, func(tx *Tx) (et.Item, error) {
		return s.model.
			Upsert(et.Json{}).
			BeforeInsert(func(tx *Tx, old, new et.Json) error {
				new["tag"] = tag
				new["format"] = "%08d"
				new["value"] = 1
				return nil
			}).
			BeforeUpdate(func(tx *Tx, old, new et.Json) error {
				value := old.Int("value")
				new["value"] = value + 1
				return nil
			}).
			Where(Eq("tag", tag)).
			OneTx(tx)
	})
	if err != nil {
		return "", err
	}
	format := item.String("format")
	value := item.Int("value")
	result := fmt.Sprintf(format, value)
	return result, nil
}

/**
* genValue: The next value of tag; in tx when given (inside a trigger, its TX)
* @param tx *Tx, tag string
* @return (int, error)
**/
func (s *Series) genValue(tx *Tx, tag string) (int, error) {
	item, err := s.locked(tx, tag, func(tx *Tx) (et.Item, error) {
		return s.model.
			Update(et.Json{}).
			BeforeUpdate(func(tx *Tx, old, new et.Json) error {
				new["value"] = old.Int("value") + 1
				return nil
			}).
			Where(Eq("tag", tag)).
			OneTx(tx)
	})
	if err != nil {
		return 0, err
	}

	return item.Int("value"), nil
}

// defaultSeries: the series of the process behind NewSerie, GenSerie and GenSerieTx (UseSeries)
var (
	defaultSeries   *Series
	defaultSeriesMu sync.RWMutex
)

/**
* useSeries: Sets the series of the process.
* @param s *Series
**/
func useSeries(s *Series) {
	defaultSeriesMu.Lock()
	defer defaultSeriesMu.Unlock()
	defaultSeries = s
}

/**
* currentSeries: The series of the process, or an error when UseSeries was not called.
* @return *Series, error
**/
func currentSeries() (*Series, error) {
	defaultSeriesMu.RLock()
	defer defaultSeriesMu.RUnlock()
	if defaultSeries == nil {
		return nil, errors.New(MSG_SERIES_NOT_DEFINED)
	}
	return defaultSeries, nil
}

/**
* tagOf: The tag without spaces, or an error when it is empty.
* @param tag string
* @return string, error
**/
func tagOf(tag string) (string, error) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return "", errors.New(MSG_SERIES_TAG_REQUIRED)
	}
	return tag, nil
}

/**
* syncSeries: Raises the series tag to the highest code of model that starts with the prefix of format (the text before
* its %), so codes created before the series are not repeated; a series already higher is not lowered.
* @param tag, format string, model *Model
* @return error
**/
func (s *Series) syncSeries(tag, format string, model *Model) error {
	if model == nil {
		return nil
	}
	if format == "" {
		format = "%08d"
	}
	prefix, _, _ := strings.Cut(format, "%")
	query := fmt.Sprintf("SELECT max(%s) AS code FROM %s WHERE %s LIKE $1", CODE, model.Table, CODE)
	rows, err := model.Db().Sql(query, prefix+"%")
	if err != nil {
		return err
	}

	last := 0
	if rows.Count > 0 {
		fmt.Sscanf(strings.TrimPrefix(rows.Result[0].Str("code"), prefix), "%d", &last)
	}

	current, err := s.getSeries(tag)
	if err != nil {
		return err
	}
	if current.Ok && current.Result.Int("value") >= last {
		return nil
	}

	return s.setSeries(tag, format, last)
}

/**
* codeOnInsert: Registers a BeforeInsert on model that sets its code from the series tag when it comes empty, in the
* transaction of the insert.
* @param model *Model, tag string
**/
func (s *Series) codeOnInsert(model *Model, tag string) {
	model.BeforeInsert(func(tx *Tx, old, new et.Json) error {
		if new.Str(CODE) != "" {
			return nil
		}
		code, err := s.genSerie(tx, tag)
		if err != nil {
			return err
		}
		new[CODE] = code
		return nil
	})
}

/**
* defineCode: Creates the series tag with its format, raises it to the highest code of model and sets the code of each
* new record of model when it comes empty; without model, only creates the series.
* @param tag, format string, model *Model
* @return error
**/
func (s *Series) defineCode(tag, format string, model *Model) error {
	tag, err := tagOf(tag)
	if err != nil {
		return err
	}
	if err := s.newSeries(tag, format); err != nil {
		return err
	}
	if model == nil {
		return nil
	}
	if err := s.syncSeries(tag, format, model); err != nil {
		return err
	}
	s.codeOnInsert(model, tag)
	return nil
}
