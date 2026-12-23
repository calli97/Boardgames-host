// Package gameengine corre las reglas de los juegos (logic.js) con goja
// (D-11) y lleva las partidas: el servidor es autoritativo (D-14), guarda el
// estado después de cada jugada y manda a cada jugador solo su vista.
package gameengine

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/dop251/goja"
)

// Límites por defecto de cada llamada a la lógica.
var (
	DefaultCallTimeout = 500 * time.Millisecond
	DefaultMaxState    = 1 << 20 // bytes de JSON por estado o vista
	maxCallStack       = 2000
	maxLogLines        = 20 // por llamada
)

// ErrTimeout: la lógica tardó más que el límite (bucle infinito, etc.).
var ErrTimeout = errors.New("la lógica del juego tardó demasiado")

// LogicError es una falla de la lógica (excepción, valor inválido).
type LogicError struct {
	Func string
	Msg  string
}

func (e *LogicError) Error() string { return fmt.Sprintf("logic.js %s: %s", e.Func, e.Msg) }

// Runtime es un intérprete aislado con un logic.js cargado. No es seguro
// para usar desde varias goroutines a la vez.
type Runtime struct {
	vm       *goja.Runtime
	call     goja.Callable
	timeout  time.Duration
	maxState int
	logger   *slog.Logger

	mu     sync.Mutex
	rng    *rand.Rand // fuente de ctx.random durante la llamada en curso
	logged int

	optional map[string]bool // funciones opcionales que trae el juego
}

// Options configura un Runtime.
type Options struct {
	Timeout  time.Duration
	MaxState int
	Logger   *slog.Logger
}

// prelude se evalúa antes del logic.js: saca lo que no es determinístico y
// deja un console que solo registra.
const prelude = `(function (g) {
  "use strict";
  var log = g.__hostLog;
  delete g.__hostLog;
  function fmt(args) {
    var out = [];
    for (var i = 0; i < args.length; i++) {
      var a = args[i];
      if (typeof a === "string") { out.push(a); continue; }
      try { out.push(JSON.stringify(a)); } catch (e) { out.push(String(a)); }
    }
    return out.join(" ");
  }
  g.console = {
    log: function () { log("log", fmt(arguments)); },
    info: function () { log("info", fmt(arguments)); },
    warn: function () { log("warn", fmt(arguments)); },
    error: function () { log("error", fmt(arguments)); },
    debug: function () { log("debug", fmt(arguments)); }
  };
  Math.random = function () { throw new Error("Math.random no está permitido: usá ctx.random"); };
  var RealDate = g.Date;
  function HostDate() {
    if (arguments.length === 0) throw new Error("new Date() sin argumentos no está permitido: la lógica tiene que ser determinística");
    var a = Array.prototype.slice.call(arguments);
    return new (Function.prototype.bind.apply(RealDate, [null].concat(a)))();
  }
  HostDate.prototype = RealDate.prototype;
  HostDate.UTC = RealDate.UTC;
  HostDate.parse = RealDate.parse;
  HostDate.now = function () { throw new Error("Date.now no está permitido: la lógica tiene que ser determinística"); };
  g.Date = HostDate;
})(globalThis);`

// bridge se evalúa después del logic.js: toma el juego registrado y arma
// la función que usa el host para llamarlo con argumentos en JSON.
const bridge = `(function (g) {
  "use strict";
  var game = g.__boardgame__;
  var hostInt = g.__hostInt;
  delete g.__hostInt;
  if (!game || typeof game !== "object") throw new Error("logic.js no registró el juego (falta defineGame)");
  ["setup", "move", "view", "status"].forEach(function (f) {
    if (typeof game[f] !== "function") throw new Error("falta la función " + f);
  });
  function int(n) {
    if (typeof n !== "number" || n !== Math.floor(n) || n < 1 || n > 2147483647) throw new Error("random.int(n): n tiene que ser un entero de 1 a 2^31-1");
    return hostInt(n);
  }
  var random = Object.freeze({
    int: int,
    die: function (sides) {
      if (sides === undefined) sides = 6;
      return int(sides) + 1;
    },
    shuffle: function (items) {
      var a = Array.prototype.slice.call(items);
      for (var i = a.length - 1; i > 0; i--) {
        var j = int(i + 1);
        var t = a[i]; a[i] = a[j]; a[j] = t;
      }
      return a;
    }
  });
  function deepFreeze(o) {
    if (o && typeof o === "object" && !Object.isFrozen(o)) {
      Object.freeze(o);
      Object.keys(o).forEach(function (k) { deepFreeze(o[k]); });
    }
    return o;
  }
  return function (name, argsJSON, withRandom) {
    var a = JSON.parse(argsJSON);
    var ctx = a.ctx;
    deepFreeze(ctx.players);
    deepFreeze(ctx.options);
    if (withRandom) ctx.random = random;
    var r = game[name].apply(game, a.args.concat([ctx]));
    if (r === undefined) r = null;
    return JSON.stringify(r);
  };
})(globalThis)`

// NewRuntime carga logic.js en un intérprete nuevo. No hay require, red,
// disco ni timers: goja no los trae y no se agregan.
func NewRuntime(logic []byte, o Options) (*Runtime, error) {
	if o.Timeout == 0 {
		o.Timeout = DefaultCallTimeout
	}
	if o.MaxState == 0 {
		o.MaxState = DefaultMaxState
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	rt := &Runtime{vm: goja.New(), timeout: o.Timeout, maxState: o.MaxState, logger: o.Logger}
	rt.vm.SetMaxCallStackSize(maxCallStack)
	g := rt.vm.GlobalObject()
	_ = g.Set("__hostLog", func(level, msg string) {
		if rt.logged >= maxLogLines {
			return
		}
		rt.logged++
		if len(msg) > 500 {
			msg = msg[:500] + "…"
		}
		rt.logger.Info("logic.js", "level", level, "msg", msg)
	})
	_ = g.Set("__hostInt", func(n int64) int64 {
		if rt.rng == nil {
			panic(rt.vm.NewGoError(errors.New("ctx.random solo está disponible en setup y move")))
		}
		return rt.rng.Int64N(n)
	})

	var callable goja.Value
	err := rt.guard("cargar", func() error {
		if _, err := rt.vm.RunString(prelude); err != nil {
			return err
		}
		if _, err := rt.vm.RunScript("logic.js", string(logic)); err != nil {
			return err
		}
		v, err := rt.vm.RunString(bridge)
		if err != nil {
			return err
		}
		callable = v
		has, err := rt.vm.RunString(`typeof globalThis.__boardgame__.remove === "function"`)
		if err != nil {
			return err
		}
		rt.optional = map[string]bool{"remove": has.ToBoolean()}
		return nil
	})
	if err != nil {
		return nil, err
	}
	fn, ok := goja.AssertFunction(callable)
	if !ok {
		return nil, &LogicError{Func: "cargar", Msg: "puente inválido"}
	}
	rt.call = fn
	return rt, nil
}

// guard corre f con el límite de tiempo y convierte las excepciones.
func (rt *Runtime) guard(name string, f func() error) (err error) {
	fired := make(chan struct{})
	timer := time.AfterFunc(rt.timeout, func() {
		rt.vm.Interrupt(ErrTimeout)
		close(fired)
	})
	defer func() {
		// Si el timer ya saltó, esperar a que termine de interrumpir antes de
		// limpiar; si no, la interrupción podría caer en la próxima llamada.
		if !timer.Stop() {
			<-fired
		}
		rt.vm.ClearInterrupt()
		if p := recover(); p != nil {
			err = &LogicError{Func: name, Msg: fmt.Sprint(p)}
		}
	}()
	err = f()
	var ie *goja.InterruptedError
	if errors.As(err, &ie) {
		return fmt.Errorf("%s: %w", name, ErrTimeout)
	}
	var ex *goja.Exception
	if errors.As(err, &ex) {
		msg := ex.Error()
		if v := ex.Value(); v != nil {
			if o, ok := v.(*goja.Object); ok {
				if m := o.Get("message"); m != nil && !goja.IsUndefined(m) {
					msg = m.String()
				}
			}
		}
		return &LogicError{Func: name, Msg: msg}
	}
	var se *goja.StackOverflowError
	if errors.As(err, &se) {
		return &LogicError{Func: name, Msg: "recursión demasiado profunda"}
	}
	if err != nil && !errors.Is(err, ErrTimeout) {
		var le *LogicError
		if !errors.As(err, &le) {
			return &LogicError{Func: name, Msg: err.Error()}
		}
	}
	return err
}

// ViewCtx es el contexto que recibe la lógica (sin random).
type ViewCtx struct {
	Players any `json:"players"`
	Options any `json:"options"`
	// Admin: quien mira o mueve es el admin.
	Admin bool `json:"admin,omitempty"`
}

// Has dice si el juego tiene esa función opcional.
func (rt *Runtime) Has(name string) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.optional[name]
}

// Call llama una función del juego. args se serializan a JSON; rng es la
// fuente de ctx.random (nil = sin random). Devuelve el resultado en JSON.
func (rt *Runtime) Call(name string, ctx ViewCtx, rng *rand.Rand, args ...any) (json.RawMessage, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if args == nil {
		args = []any{}
	}
	in, err := json.Marshal(struct {
		Args []any   `json:"args"`
		Ctx  ViewCtx `json:"ctx"`
	}{args, ctx})
	if err != nil {
		return nil, err
	}
	rt.rng, rt.logged = rng, 0
	defer func() { rt.rng = nil }()
	var out string
	err = rt.guard(name, func() error {
		v, err := rt.call(goja.Undefined(), rt.vm.ToValue(name), rt.vm.ToValue(string(in)), rt.vm.ToValue(rng != nil))
		if err != nil {
			return err
		}
		if goja.IsUndefined(v) || goja.IsNull(v) {
			return &LogicError{Func: name, Msg: "el resultado no se puede pasar a JSON"}
		}
		out = v.String()
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(out) > rt.maxState {
		return nil, &LogicError{Func: name, Msg: fmt.Sprintf("el resultado ocupa %d bytes (máximo %d)", len(out), rt.maxState)}
	}
	if !json.Valid([]byte(out)) {
		return nil, &LogicError{Func: name, Msg: "resultado no es JSON"}
	}
	return json.RawMessage(out), nil
}
