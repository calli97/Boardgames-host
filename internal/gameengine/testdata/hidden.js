// Juego con información oculta: cada uno tiene una mano que solo ve él.
(function () {
  function card(n) { return "carta-" + (n < 10 ? "0" : "") + n; }
  var game = {
    setup: function (ctx) {
      var deck = [];
      for (var i = 1; i <= 30; i++) deck.push(card(i));
      deck = ctx.random.shuffle(deck);
      var hands = {};
      ctx.players.forEach(function (p) { hands[p.id] = deck.splice(0, 3); });
      return { hands: hands, deck: deck, table: [], turn: 0 };
    },
    move: function (s, player, m, ctx) {
      var hand = s.hands[player];
      var i = hand.indexOf(m && m.play);
      if (i < 0) return { ok: false, error: { code: "not_in_hand", message: "no tenés esa carta" } };
      var hands = JSON.parse(JSON.stringify(s.hands));
      hands[player].splice(i, 1);
      var draw = ctx.random.int(2) === 0 && s.deck.length > 0;
      var deck = s.deck.slice();
      if (draw) hands[player].push(deck.shift());
      return { ok: true, state: { hands: hands, deck: deck, table: s.table.concat([m.play]), turn: (s.turn + 1) % ctx.players.length } };
    },
    view: function (s, viewer, ctx) {
      var counts = {};
      Object.keys(s.hands).forEach(function (k) { counts[k] = s.hands[k].length; });
      return { me: viewer, hand: viewer ? s.hands[viewer] : null, counts: counts, table: s.table, deckCount: s.deck.length };
    },
    status: function (s, ctx) {
      var left = 0;
      Object.keys(s.hands).forEach(function (k) { left += s.hands[k].length; });
      if (left === 0 || s.table.length >= 8) return { phase: "over", ranking: [ctx.players.map(function (p) { return p.id; })] };
      return { phase: "playing", activePlayers: [ctx.players[s.turn].id], label: "Mesa: " + s.table.length };
    }
  };
  globalThis.__boardgame__ = game;
})();
