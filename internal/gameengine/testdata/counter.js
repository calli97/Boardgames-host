// Juego mínimo: por turnos se suma 1..3 (o se tira un dado) hasta llegar a la meta.
(function () {
  var game = {
    setup: function (ctx) {
      return { total: 0, turn: 0, rolls: [], meta: ctx.options.meta || 10 };
    },
    move: function (s, player, m, ctx) {
      var add;
      if (m && m.roll) add = ctx.random.die(6);
      else add = m && m.add;
      if (!(add >= 1 && add <= 6)) return { ok: false, error: { code: "bad_add", message: "sumá de 1 a 3 o tirá el dado" } };
      if (!m.roll && add > 3) return { ok: false, error: { code: "bad_add", message: "sumá de 1 a 3" } };
      var rolls = m.roll ? s.rolls.concat([add]) : s.rolls;
      return { ok: true, state: { total: s.total + add, turn: (s.turn + 1) % ctx.players.length, rolls: rolls, meta: s.meta } };
    },
    view: function (s, viewer, ctx) { return { total: s.total, rolls: s.rolls, meta: s.meta }; },
    status: function (s, ctx) {
      if (s.total >= s.meta) {
        var last = ctx.players[(s.turn + ctx.players.length - 1) % ctx.players.length].id;
        return { phase: "over", ranking: [[last]], label: "Llegó a " + s.total };
      }
      return { phase: "playing", activePlayers: [ctx.players[s.turn].id] };
    }
  };
  globalThis.__boardgame__ = game;
})();
