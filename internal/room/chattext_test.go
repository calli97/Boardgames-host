package room

import (
	"strings"
	"testing"
)

func TestMessyText(t *testing.T) {
	bad := map[string]string{
		"cartel de bloques": "░█████╗░░█████╗░██╗░░░░░██╗ ██╔══██╗██╔══██╗",
		"cartel de líneas":  "╭━━━╮╱╱╭╮╭╮╱╱╱╱╱╱╱╱ ┃╭━╮┃╱╱┃┃┃┃╱╱╱╱",
		"curseado corto":    "C̸̡͍͐̈́͝a̸̙͍͘̕͝l̴͚̘͉̒̽͝l̸͇̼͍̾̿͌i̵̫̙̔͑ e̵̟̼̘͆͘͝r̸͇͔͎̓͊͐e̵̡̠̘̓̕͠s̵̡͇͔̕͠͝",
		"curseado largo":    "C̸͔̤͕͇̫͎͓̣̥̗͚̗̳̗̪̫̮͆͒̈́̍́̽͛̀͛̿͛̆̈́͐̀̀̆͑̌̉́̋͋ͅa̴̳͔͎͈̞̮̜͕̮̦̪̙͈̠͓͍̗͎͚̳̜̠̬͂̓́̐̾̃̽̃̃̓͐̃̀̚ͅ",
		"una sola letra":    "hola a todos, buenas C" + strings.Repeat("\u0301", 6),
		"con invisibles":    "a" + strings.Repeat("\u0336\u200d", 5),
		"tachado":           "h̶o̶l̶a̶ g̶e̶n̶t̶e̶",
		"braille":           strings.Repeat("⣿⣀", 10),
	}
	for name, s := range bad {
		if !messyText(s) {
			t.Errorf("%s: tendría que frenarse: %q", name, s)
		}
	}
	good := []string{
		"¡Qué jugada, ñandú! ¿Cambiás pingüinos por acción?",
		"man\u0303ana sera\u0301 otro di\u0301a, corazo\u0301n, a\u0301rbol, ti\u0301o", // acentos separados (macOS)
		"mbaʼéichapa, g̃uarani, hag̃ua, og̃uahẽ",
		"😂😂😂 👨‍👩‍👧‍👦 👁️‍🗨️ ❤️‍🔥 👍🏽 🇦🇷 1️⃣2️⃣3️⃣4️⃣5️⃣6️⃣",
		"(╯°□°)╯︵ ┻━┻ ¯\\_(ツ)_/¯ ┻━┻ ︵ヽ(`Д´)ﾉ︵ ┻━┻",
		"Tiếng Việt: được rồi", "שָׁלוֹם", "السَّلَامُ عَلَيْكُمْ", "ที่นี่", "नमस्ते", "привет 你好 こんにちは",
		"ddddddddddddddddddd", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "JAJAJAJA!!!!!!!", "----------", "",
	}
	for _, s := range good {
		if messyText(s) {
			t.Errorf("tendría que pasar: %q", s)
		}
	}
}

func TestChatRejectsMessyText(t *testing.T) {
	r := New(Config{})
	a := join(t, r, "1", "Nahuel", "admin")
	b := join(t, r, "2", "Ana", "player")
	a.drain()
	b.drain()
	a.expectErr(r, `{"t":"chat.send","text":"h̶o̶l̶a̶ g̶e̶n̶t̶e̶"}`, "bad_message")
	for _, m := range b.drain() {
		if m["t"] == "chat" {
			t.Fatalf("le llegó a los demás: %v", m)
		}
	}
	if len(r.history) != 0 {
		t.Fatal("quedó en el historial")
	}
}
