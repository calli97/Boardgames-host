import { describe, expect, it } from "vitest";
import { forgetGuest, loadGuest, parseCode, pauseGuest, saveGuest } from "./guest";
import { returnCode } from "./router";

function store() {
  const m = new Map<string, string>();
  return {
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
    removeItem: (k: string) => void m.delete(k),
  };
}

describe("invitado guardado", () => {
  it("guarda, pausa al salir y reactiva al volver", () => {
    const s = store();
    expect(loadGuest(s)).toBeNull();
    saveGuest({ id: 3, name: "Pepe", code: "AAAA-BBBB" }, s);
    expect(loadGuest(s)).toEqual({ id: 3, name: "Pepe", code: "AAAA-BBBB", auto: true });
    pauseGuest(s);
    expect(loadGuest(s)?.auto).toBe(false);
    saveGuest({ id: 3, name: "Pepe", code: "AAAA-BBBB" }, s);
    expect(loadGuest(s)?.auto).toBe(true);
  });
  it("solo olvida el código que falló", () => {
    const s = store();
    saveGuest({ id: 3, name: "Pepe", code: "BUENO" }, s);
    forgetGuest("OTRO", s);
    expect(loadGuest(s)).not.toBeNull();
    forgetGuest("BUENO", s);
    expect(loadGuest(s)).toBeNull();
  });
  it("ignora datos rotos y almacenamiento bloqueado", () => {
    const s = store();
    s.setItem("bg.guest", "{");
    expect(loadGuest(s)).toBeNull();
    const boom = () => { throw new Error("bloqueado"); };
    const blocked = { getItem: boom, setItem: boom, removeItem: boom };
    expect(loadGuest(blocked)).toBeNull();
    expect(() => saveGuest({ id: 1, name: "a", code: "b" }, blocked)).not.toThrow();
  });
  it("acepta el código o el link entero", () => {
    expect(parseCode(" abcd-efgh ")).toBe("abcd-efgh");
    expect(parseCode("https://1.2.3.4/volver/ABCD-EFGH")).toBe("ABCD-EFGH");
    expect(returnCode("/volver/ABCD-EFGH-JKLM-NPQR")).toBe("ABCD-EFGH-JKLM-NPQR");
    expect(returnCode("/join/ABCD-EFGH-JKLM-NPQR")).toBeNull();
  });
});
