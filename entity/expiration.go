package entity

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/timezone"
)

// El vencimiento: el comportamiento que se hace solo sobre los registros que llevan unos días sin cambiar (o desde otra
// fecha) en sus estados de origen. Cuándo se corre es de quien usa la entidad

const maxDays = 36500

/**
* expiration: El vencimiento de la entidad
**/
type expiration struct {
	behavior, field string
	days            int
}

/**
* expiration: Revisa el vencimiento {behavior, days, field?}: su comportamiento sale de unos estados a otro (si no, vencería
* siempre) y no pide parámetros
* @param value any, behaviors any
**/
func (v *validator) expiration(value, behaviors any) {
	if value == nil {
		return
	}
	item, ok := object(value)
	if !ok {
		v.fail(MSG_MUST_BE_OBJECT, "expiration")
		return
	}
	if days, ok := convert(et.FLOAT.Str(), item["days"]); !ok || days == nil || !wholeDays(days) {
		v.fail(MSG_EXPIRE_DAYS, maxDays)
	}
	field := item.Str("field")
	if field == "" {
		field = fieldUpdated
	}
	v.field("expiration", field)
	if kind := v.kinds[field]; v.fields[field] && kind != et.DATETIME.Str() {
		v.fail(MSG_EXPIRE_FIELD, field)
	}

	name := item.Str("behavior")
	list, _ := objects(behaviors)
	index := slices.IndexFunc(list, func(row et.Json) bool { return row.Str("name") == name })
	if name == "" || index < 0 {
		v.fail(MSG_EXPIRE_BEHAVIOR, name)
		return
	}
	action := behaviorOf(list[index])
	if action.to == "" || len(action.from) == 0 || slices.Contains(action.from, action.to) {
		v.fail(MSG_EXPIRE_STATES, name)
	}
	if slices.ContainsFunc(action.params, func(param et.Json) bool { return param.Bool("required") }) {
		v.fail(MSG_EXPIRE_PARAMS, name)
	}
}

/**
* wholeDays: Si un número es una cantidad de días válida
* @param value any
* @return bool
**/
func wholeDays(value any) bool {
	number := et.Json{"days": value}.Num("days")

	return number >= 0 && number <= maxDays && number == math.Trunc(number)
}

/**
* Expires: El comportamiento con que vencen los registros (vacío: no vencen)
* @return string
**/
func (e *Entity) Expires() string {
	return e.expiration.behavior
}

/**
* overdue: La consulta de los registros vencidos en un momento
* @param limit time.Time, after string: solo los de id mayor
* @return *jsql.Query
**/
func (r *Records) overdue(limit time.Time, after string) *jsql.Query {
	action, _ := r.entity.behavior(r.entity.expiration.behavior)
	from := []any{}
	for _, state := range action.from {
		from = append(from, state)
	}
	result := r.table.
		Where(jsql.In(r.entity.stateField, from)).
		And(jsql.LessEq(r.entity.expiration.field, limit))
	if r.entity.kindField != "" {
		result = result.And(jsql.Eq(r.entity.kindField, r.entity.kindValue))
	}
	if after != "" {
		result = result.And(jsql.More(fieldId, after))
	}

	return result
}

/**
* expireLimit: La fecha hasta la que un registro está vencido
* @return time.Time
**/
func (r *Records) expireLimit() time.Time {
	return timezone.Now().AddDate(0, 0, -r.entity.expiration.days)
}

/**
* CountExpired: Cuántos registros están vencidos
* @return int, error
**/
func (r *Records) CountExpired() (int, error) {
	if r.entity.expiration.behavior == "" {
		return 0, nil
	}

	return r.overdue(r.expireLimit(), "").Count()
}

/**
* Expired: Los ids de los registros vencidos, por orden de id
* @param after string: el último id ya visto, limit int
* @return []string, error
**/
func (r *Records) Expired(after string, limit int) ([]string, error) {
	result := []string{}
	if r.entity.expiration.behavior == "" {
		return result, nil
	}
	items, err := r.overdue(r.expireLimit(), after).Select(fieldId).OrderBy(fieldId, true).Limit(1, limit)
	if err != nil {
		return nil, err
	}
	for _, row := range items.Result {
		result = append(result, row.Str(fieldId))
	}

	return result, nil
}

/**
* Expire: Vence un registro: hace su comportamiento si, al momento de guardarlo, sigue vencido
* @param id string
* @return et.Item, bool: si venció (false: cambió entretanto), error
**/
func (r *Records) Expire(id string) (et.Item, bool, error) {
	name := r.entity.expiration.behavior
	if name == "" {
		return et.Item{}, false, errors.New(MSG_EXPIRE_NONE)
	}
	result, err := r.do(id, name, et.Json{}, Actor{System: true, Reason: fmt.Sprintf(MSG_EXPIRE_REASON, r.entity.expiration.days)}, func(tx *jsql.Tx) error {
		still, err := r.overdue(r.expireLimit(), "").And(jsql.Eq(fieldId, id)).ExistsTx(tx)
		if err == nil && !still {
			err = errNotExpired
		}
		return err
	})
	if errors.Is(err, errNotExpired) {
		return et.Item{}, false, nil
	}

	return result, err == nil, err
}

var errNotExpired = errors.New("not expired")
