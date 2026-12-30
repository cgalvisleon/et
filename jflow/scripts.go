package jflow

import (
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jsql"
	"github.com/cgalvisleon/et/jwf"
	"github.com/cgalvisleon/et/timezone"
	"github.com/dop251/goja"
)

/**
* scriptsCrud: Los métodos comunes sobre la biblioteca de scripts
* @return entity
**/
func (s *Store) scriptsCrud() entity {
	return entity{
		model:       func() *jsql.Model { return s.scripts },
		notFound:    &MSG_SCRIPT_NOT_FOUND,
		notEditable: &MSG_SCRIPT_NOT_EDITABLE,
		deleted:     &MSG_SCRIPT_DELETED_SUCCESSFULLY,
		module:      true,
	}
}

/**
* scriptData: Los atributos de un script que vienen, revisados: name, language (javascript), version (1 o más),
* description, module_id (en _source: la tabla no lo tiene de columna) y config (con el código en config.code)
* @param data et.Json
* @return et.Json, error
**/
func scriptData(data et.Json) (et.Json, error) {
	row := et.Json{}
	if _, has := data["name"]; has {
		name := data.TrimString("name")
		if name == "" {
			return nil, errors.New(MSG_NAME_REQUIRED)
		}
		row["name"] = name
	}

	if _, has := data["language"]; has {
		if data.ValStr(jwf.LANGUAGE_JAVASCRIPT, "language") != jwf.LANGUAGE_JAVASCRIPT {
			return nil, errors.New(MSG_SCRIPT_LANGUAGE)
		}
		row["language"] = jwf.LANGUAGE_JAVASCRIPT
	}

	if _, has := data["version"]; has {
		version := data.Int("version")
		if version < 1 {
			return nil, errors.New(MSG_SCRIPT_VERSION)
		}
		row["version"] = version
	}

	if _, has := data["description"]; has {
		row["description"] = data.TrimString("description")
	}

	if _, has := data[MODULE_ID]; has {
		row[MODULE_ID] = data.TrimString(MODULE_ID)
	}

	if raw, has := data["config"]; has {
		config, err := configOf(raw)
		if err != nil {
			return nil, err
		}
		row["config"] = config
	}

	return row, nil
}

/**
* withScript: El config de un script con su jwf.Script (code, language, name, description, version)
* @param config, row et.Json
* @return et.Json
**/
func withScript(config, row et.Json) et.Json {
	config["code"] = config.Str("code")
	config["language"] = row.Str("language")
	config["name"] = row.Str("name")
	config["description"] = row.Str("description")
	config["version"] = row.Int("version")
	return config
}

/**
* scriptTaken: Si otro script ya tiene el nombre y la versión
* @param new et.Json, id string
* @return error
**/
func (s *Store) scriptTaken(new et.Json, id string) error {
	query := s.scripts.
		Where(jsql.Eq("name", new.Str("name"))).
		And(jsql.Eq("version", new.Int("version")))
	if id != "" {
		query = query.And(jsql.Neg(jsql.ID, id))
	}

	exists, err := query.Exists()
	if err != nil {
		return err
	}

	if exists {
		return errors.New(MSG_SCRIPT_TAKEN)
	}

	return nil
}

/**
* NewScript: Crea un script de la biblioteca (id script:<name>)
* @param data et.Json
* @return et.Item, error
**/
func (s *Store) NewScript(data et.Json) (et.Item, error) {
	name := data.TrimString("name")
	if name == "" {
		return et.Item{}, errors.New(MSG_NAME_REQUIRED)
	}

	row, err := scriptData(data)
	if err != nil {
		return et.Item{}, err
	}

	if _, has := row["language"]; !has {
		row["language"] = jwf.LANGUAGE_JAVASCRIPT
	}
	if _, has := row["version"]; !has {
		row["version"] = 1
	}

	row[MODULE_ID] = row.Str(MODULE_ID)
	if err := s.moduleOf(row); err != nil {
		return et.Item{}, err
	}

	row[jsql.ID] = fmt.Sprintf(`script:%s`, name)
	row["name"] = name
	row["config"] = withScript(row.Json("config"), row)
	now := timezone.Now()
	return s.scripts.
		Insert(row).
		BeforeInsert(func(tx *jsql.Tx, old, new et.Json) error {
			if err := s.scriptTaken(new, ""); err != nil {
				return err
			}

			code, err := s.host.Code(SerieScript)
			if err != nil {
				return err
			}
			new[jsql.CODE] = code
			new[jsql.CREATED_AT] = now
			new[jsql.UPDATED_AT] = now
			new[jsql.STATUS] = jsql.ACTIVE
			return nil
		}).
		One()
}

/**
* UpdateScript: Actualiza un script (solo lo que viene; el nombre es su id y no cambia)
* @param id string, data et.Json
* @return et.Item, error
**/
func (s *Store) UpdateScript(id string, data et.Json) (et.Item, error) {
	delete(data, "name")
	row, err := scriptData(data)
	if err != nil {
		return et.Item{}, err
	}

	if err := s.moduleOf(row); err != nil {
		return et.Item{}, err
	}

	current, err := s.scriptsCrud().row(id)
	if err != nil {
		return et.Item{}, err
	}

	config := current.Result.Json("config")
	if _, has := row["config"]; has {
		config = row.Json("config")
	}
	merged := et.Json{}
	maps.Copy(merged, current.Result)
	maps.Copy(merged, row)
	row["config"] = withScript(config, merged)
	return s.scriptsCrud().update(id, row, func(new et.Json) error {
		return s.scriptTaken(et.Json{"name": merged.Str("name"), "version": merged.Int("version")}, id)
	})
}

/**
* GetScript: Un script de la biblioteca
* @param id string
* @return et.Item, error
**/
func (s *Store) GetScript(id string) (et.Item, error) {
	return s.scriptsCrud().get(id)
}

/**
* QueryScripts: Una página de la biblioteca de scripts
* @param query Query
* @return et.List, error
**/
func (s *Store) QueryScripts(query Query) (et.List, error) {
	return s.scriptsCrud().query(query)
}

/**
* DeleteScript: Borra un script de la biblioteca
* @param id string
* @return et.Item, error
**/
func (s *Store) DeleteScript(id string) (et.Item, error) {
	return s.scriptsCrud().remove(id)
}

/**
* scriptCode: El código de un script activo de la biblioteca por su nombre
* @param name string
* @return string, error
**/
func (s *Store) scriptCode(name string) (string, error) {
	current, err := s.scriptsCrud().row(fmt.Sprintf(`script:%s`, name))
	if err != nil || current.Result.Str(jsql.STATUS) != jsql.ACTIVE {
		return "", fmt.Errorf(MSG_SCRIPT_REQUIRE, name)
	}

	return current.Result.ValStr("", "config", "code"), nil
}

/**
* require: La función require de los scripts: carga un script de la biblioteca como módulo CommonJS
* @param call goja.FunctionCall, vm *goja.Runtime
* @return goja.Value
**/
func (s *Store) require(call goja.FunctionCall, vm *goja.Runtime) goja.Value {
	arg := call.Argument(0)
	name := strings.TrimSpace(arg.String())
	if goja.IsUndefined(arg) || goja.IsNull(arg) || name == "" {
		panic(vm.NewGoError(errors.New(MSG_SCRIPT_REQUIRE_NAME)))
	}

	modules, ok := vm.Get("__modules").(*goja.Object)
	if !ok {
		modules = vm.NewObject()
		vm.Set("__modules", modules)
	}

	if loaded := modules.Get(name); loaded != nil && !goja.IsUndefined(loaded) {
		return loaded.ToObject(vm).Get("exports")
	}

	code, err := s.scriptCode(name)
	if err != nil {
		panic(vm.NewGoError(err))
	}

	// Entra al caché antes de correr: un require circular recibe lo exportado hasta ese momento
	module := vm.NewObject()
	exports := vm.NewObject()
	module.Set("exports", exports)
	modules.Set(name, module)

	value, err := vm.RunScript("script:"+name, "(function(module, exports, require) {\n"+code+"\n})")
	if err != nil {
		modules.Delete(name)
		panic(vm.NewGoError(err))
	}

	fn, _ := goja.AssertFunction(value)
	if _, err := fn(goja.Undefined(), module, exports, vm.Get("require")); err != nil {
		modules.Delete(name)
		panic(vm.NewGoError(err))
	}

	return module.Get("exports")
}
