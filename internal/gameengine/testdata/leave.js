// Como counter.js, pero el admin puede sumar por otro y sacar jugadores.
(function () {
  function next(s, turn) {
    do turn = (turn + 1) % s.ids.length; while (s.out.indexOf(s.ids[turn]) >= 0);
    return turn;
  }
  function copy(s) { return JSON.parse(JSON.stringify(s)); }
  globalThis.__boardgame__ = {
    setup: function (ctx) {
      return { total: 0, turn: 0, ids: ctx.players.map(function (p) { return p.id; }), out: [], by: [] };
    },
    move: function (s0, player, m, ctx) {
      var s = copy(s0), who = m.player || player;
      if (who !== player && !ctx.admin) return { ok: false, error: { code: "admin", message: "solo el admin" } };
      if (who !== s.ids[s.turn]) return { ok: false, error: { code: "turn", message: "no le toca" } };
      s.total += m.add;
      s.by.push(player);
      s.turn = next(s, s.turn);
      return { ok: true, state: s };
    },
    remove: function (s0, player, ctx) {
      if (s0.total === 7) return { ok: false, error: { code: "no", message: "ahora no" } };
      if (s0.total === 8) throw new Error("falla");
      var s = copy(s0);
      s.out.push(player);
      s.left = ctx.players.filter(function (p) { return p.left; }).map(function (p) { return p.id; });
      s.dice = ctx.random.int(1000);
      if (s.ids[s.turn] === player) s.turn = next(s, s.turn);
      return { ok: true, state: s };
    },
    view: function (s, viewer, ctx) { return { total: s.total, by: s.by, out: s.out, left: s.left, admin: ctx.admin === true }; },
    status: function (s) { return { phase: "playing", activePlayers: [s.ids[s.turn]], adminMoves: s.total < 100 }; }
  };
})();
