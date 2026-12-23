# Boardgames-host

Servidor para jugar juegos de mesa con amigos desde el navegador. Un solo
binario (`bgh`) que sirve el front, la API y el WebSocket en un mismo puerto.

Estado: se puede jugar de punta a punta. `bgh init` crea el admin, `bgh start`
levanta el host (front en React, login, invitaciones, sala, instalador de
juegos desde GitHub, partidas) y `bgh netcheck` diagnostica la red.

## Instalar

En Linux (amd64 o arm64), desde el último release:

```bash
curl -fsSL https://raw.githubusercontent.com/calli97/Boardgames-host/master/install.sh | sh
```

Baja `bgh-linux-<arch>`, verifica la suma de `SHA256SUMS` y lo deja en
`~/.local/bin` (con `sh -s -- --system`, en `/usr/local/bin` usando sudo).
Opciones: `--version vX.Y.Z`, `--dir CARPETA`. Después:

```bash
bgh init                 # usuario admin y puerto
bgh start                # o, para que arranque solo:
bgh service install      # unidad de systemd de usuario (sin sudo)
sudo bgh service install --system   # o unidad de sistema, corre como tu usuario
bgh service status
bgh service uninstall    # frena el servicio y borra la unidad (los datos quedan)
```

Con la unidad de usuario, para que siga corriendo sin tu sesión abierta:
`sudo loginctl enable-linger $USER`. `bgh service` nunca llama a sudo por su
cuenta.

### Actualizar

```bash
bgh update --check       # ¿hay una versión nueva?
bgh update               # pregunta antes de seguir (--yes para no preguntar)
bgh update --rollback    # vuelve a la versión y la base del último backup
```

`bgh update` baja el último release, verifica su SHA-256, frena el servicio,
guarda el binario y la base en `<datos>/backups/` (quedan los últimos 5),
reemplaza `bgh`, arranca y espera a que el host conteste. Si la versión nueva
no arranca, vuelve sola al binario y la base de antes. Una partida en curso se
corta unos segundos y queda preparada en la Sala: el admin la sigue con
"Continuar partida". Si el servicio es de sistema, va con
`sudo`. Si el host corre con `bgh start` en una terminal, hay que cerrarlo
antes. `--rollback` pierde lo que pasó después del backup; correrlo otra vez lo
deshace. El certificado y los juegos instalados no se tocan.

Desde una versión sin `bgh update` (v0.1.x): frenar el host, copiar la carpeta
de datos, volver a correr `install.sh` y arrancarlo.

Un `bgh` se niega a abrir una base que ya migró una versión más nueva.

Con Docker: `docker compose pull && docker compose up -d`.

**Juegos:** en el panel del admin, "Buscar versión nueva" al lado de cada juego
mira el último release y ofrece instalarlo en lugar de la versión anterior. Si
el juego tiene partidas sin terminar, primero avisa cuáles se van a perder, y
recién las borra cuando la versión nueva ya quedó instalada.

### Docker (opcional)

Imagen `ghcr.io/calli97/boardgames-host` (distroless, amd64 y arm64), con los
datos en el volumen `/data`. Con el `docker-compose.yml` de ejemplo:

```bash
docker compose run --rm bgh init --admin TU_USUARIO
docker compose up -d
```

### Publicar una versión

Pushear un tag `vX.Y.Z`: la Action `release` corre los tests, compila los dos
binarios estáticos con la versión, arma `SHA256SUMS` y crea el release (con
`install.sh`). La Action `docker` publica la imagen en GHCR con el mismo tag.

## Compilar

Requiere Go 1.26+. Todo es Go puro (`CGO_ENABLED=0`), incluida la base SQLite.
El front ya compilado está commiteado en `web/dist`, así que para compilar el
binario no hace falta Node.

```bash
bash scripts/build.sh       # bin/bgh
bash scripts/build.sh all   # bin/bgh-linux-amd64 y bin/bgh-linux-arm64
go test ./...
```

## Comandos

```bash
bgh init                        # pregunta usuario admin, contraseña (oculta) y puerto
echo "$CLAVE" | bgh init --admin nahuel --password-stdin --addr 8080   # sin preguntas (scripts)
bgh admin reset-password nahuel # cambia la contraseña y cierra sus sesiones
bgh start                       # levanta el host y muestra el cartel de IP
bgh start --addr :8080          # otro puerto que el del config
bgh start --probe http://mi-vps:7070 --token SECRETO   # + prueba real del puerto con el host corriendo
bgh start --no-netcheck         # sin diagnóstico de red al arrancar
bgh netcheck --port 8080        # ¿IPv4 pública, NAT, CGNAT? ¿IPv6?
bgh netcheck --probe http://mi-vps:7070 --token SECRETO   # + prueba real del puerto
bgh probe --listen :7070 --token SECRETO                  # en una máquina con IP pública
bgh version
```

`bgh netcheck --json` da la salida en JSON y `-v` muestra cada consulta.

### Config y datos

| Qué | Dónde | Cambiarlo |
|---|---|---|
| Config (`addr`, `data_dir`, `probe_url`, `probe_token`, `relay`, `https_addr`…) | `~/.config/boardgames-host/config.toml` | `--config` o `BGH_CONFIG` |
| Datos (base `boardgames.db`, más adelante juegos y logs) | `~/.local/share/boardgames-host/` | `--data` o `BGH_DATA` |

Prioridad: flag > variable de entorno > config.toml > valor por defecto. La
contraseña del admin **nunca** va en el config: en la base solo queda su hash
argon2id. `bgh init` no pisa un admin existente salvo con `--force`, y
`bgh start` se niega a arrancar si no hay admin.

La base es SQLite (driver Go puro). El esquema se versiona con migraciones SQL
de goose embebidas en el binario (`internal/db/migrations/`) que se aplican
solas al arrancar; GORM se usa solo para las consultas.

### Login (API)

| Método y ruta | Qué hace |
|---|---|
| `POST /api/auth/login` `{"username","password"}` | Abre sesión: cookie `bgh_session` (HttpOnly, SameSite=Lax, Secure con HTTPS), 30 días. |
| `POST /api/auth/logout` | Cierra la sesión (204). |
| `GET /api/me` | Usuario logueado, o 401. |
| `GET /api/netinfo` | Datos del cartel de IP. Solo admin (401/403). |
| `POST /api/join/{token}` `{"nickname"}` | Entra con un link de invitación: crea un usuario invitado y abre sesión. |
| `POST /api/return` `{"code"}` | Un invitado vuelve a entrar como el mismo usuario con su código. |
| `POST /api/me/return-code`, `POST /api/admin/users/{id}/return-code` | Genera un código para volver: el propio, o el de un invitado (admin). |
| `POST /api/admin/games/{id}/check`, `.../update` | Busca un release más nuevo del juego; lo instala. |
| `POST /api/admin/host/check` | Dice si hay una versión nueva del host. |
| `POST /api/admin/invites` `{"ttlHours","maxUses"}` | Crea un link `/join/<token>` (el token se muestra una sola vez). |
| `GET /api/admin/invites`, `DELETE /api/admin/invites/{id}` | Lista y revoca invitaciones. |
| `POST/GET /api/admin/users` | Crea (`username`, `password`, `role`) y lista usuarios. |
| `PATCH /api/admin/users/{id}` | `disabled`, `role`, `password`, `displayName`. |
| `DELETE /api/admin/users/{id}` | Borra un usuario. |

- El token es aleatorio (32 bytes); en la base solo queda su SHA-256.
- Usuario inexistente, contraseña mala o usuario desactivado dan el mismo
  error y tardan lo mismo.
- Después de 5 intentos fallidos en 5 minutos desde una IP, responde 429 con
  `Retry-After`. Se usa la IP real de la conexión, no `X-Forwarded-For`. Lo
  mismo para links de invitación inválidos.
- Invitados (D-09): rol `guest`, sin contraseña, con un apodo único (no puede
  repetir el de nadie, real o invitado). Su username interno es
  `guest:<aleatorio>`, que no choca con usuarios reales porque esos no aceptan
  `:`. La invitación vence por tiempo o por usos.
- Volver a entrar: la cookie dura 30 días, así que alcanza con abrir la URL del
  host. Además cada invitado recibe un código propio que su navegador guarda
  (`localStorage`): si se pierde la cookie, vuelve solo con el mismo apodo,
  asiento y partida. Para otro navegador o dispositivo está el link personal
  `/volver/CODIGO` ("Mi link", o "Link para volver" en el panel del admin). En
  la base solo queda el SHA-256 del código, y los intentos fallidos cuentan
  para el mismo límite que el login.
- Siempre queda al menos un admin activo; el admin no puede desactivarse ni
  borrarse a sí mismo. Desactivar o cambiar la contraseña cierra las sesiones.

### Cartel de IP (`bgh start`)

Apenas abre el puerto, `bgh start` corre `netcheck` en segundo plano y
muestra un recuadro con las URLs para entrar:

```
┌────────────────────────────────────────────────────────────┐
│ BoardGames Host v0.1 corriendo                             │
│ Local:    http://192.168.0.100:8080                        │
│ Internet: http://198.51.100.236:8080  ✔ alcanzable         │
│ IPv6:     http://[2001:db8:abc:def::1]:8080  ? sin probar  │
└────────────────────────────────────────────────────────────┘
```

- Solo se llama "Internet" a la IPv4 que pasó la prueba; si no, aparece como
  `IPv4:` con `✘ no alcanzable` o `? sin probar` y la sugerencia principal.
- La IPv6 que se muestra es la estable (no la temporaria de privacidad).
- Mientras corre, el host responde el nonce en `/.well-known/bgh-probe`, así
  la prueba con `--probe` funciona sin cerrar el servidor.
- Lo mismo está en JSON en `GET /api/netinfo` (solo admin).

### Cómo decide `netcheck`

1. Lista las IPs de las interfaces. Si alguna IPv4 es pública, la máquina está expuesta directo (caso VPS).
2. Pregunta la IPv4 y la IPv6 vistas desde afuera a varios servicios HTTP (ipify, ifconfig.me, icanhazip) y STUN (Google, Cloudflare), y toma la que más se repite.
3. Le pide al router su IP WAN por NAT-PMP y, si no responde, por UPnP-IGD.
   - WAN en `100.64.0.0/10` → CGNAT.
   - WAN privada → doble NAT.
   - WAN igual a la vista → NAT con IP pública (se puede abrir el puerto).
   - WAN pública pero distinta → NAT del proveedor.
4. Con `--probe`, abre el puerto y le pide a un `bgh probe` externo que se conecte de vuelta a la IP desde la que llegó el pedido, por IPv4 y por IPv6. El host responde un nonce aleatorio, así se sabe que contestó este host y no otro servicio.

El probe solo se conecta a la IP de quien pregunta (no sirve para escanear a
terceros), tiene un límite de un pedido cada 2 segundos por IP y puede exigir
un token.

### Modo relay (detrás de CGNAT)

Si tu conexión no tiene IPv4 pública (CGNAT) y nadie llega por IPv6, el host
puede salir por un relay en una máquina con IP pública (una VPS barata):

```bash
# en la VPS
bgh relay --listen :80 --tunnel :7000 --token UN_TOKEN_LARGO
# en tu casa
bgh start --relay mi-vps.com:7000 --relay-token UN_TOKEN_LARGO
```

El host abre una conexión saliente al relay (TLS 1.3 + yamux), así que no
hay que abrir puertos en el router. Los jugadores entran a la URL del relay
y cada conexión pasa por el túnel (HTTP y WebSocket). Detalles:

- **Autenticación mutua con el token, sin mandarlo:** cada lado demuestra que
  lo tiene con un HMAC atado a la sesión TLS (channel binding). Un
  intermediario no puede hacerse pasar por ninguno de los dos.
- **IP real del jugador:** el relay la manda al principio de cada stream del
  túnel y el host la usa como dirección de la conexión (para el límite de
  intentos de login). No es un header HTTP, así que no se puede falsear.
- **Reconexión** con backoff (1 s a 30 s) y keepalive cada 15 s. Si el host
  no está conectado, el relay espera 5 s y responde una página 503.
- `--public-url` en el relay si tiene dominio; si no, la URL se arma con el
  nombre del relay y su puerto. El cartel y el panel del admin muestran esa
  URL, y los links de invitación usan esa dirección para la gente de afuera.
- También en el config: `relay = "mi-vps.com:7000"` y `relay_token = "..."`,
  o `BGH_RELAY` y `BGH_RELAY_TOKEN`.

Entre el jugador y el relay el tráfico va por HTTP, salvo que se active HTTPS
en el relay (abajo).

### HTTPS automático

Activo por defecto (`--no-https` o `https = false` en el config para
apagarlo). Si el host tiene una IPv4 pública, pide un certificado de Let's
Encrypt **para la IP** y lo renueva solo (certmagic). Let's Encrypt emite
certificados para direcciones IP desde enero de 2026, solo con el perfil
`shortlived` (~6 días); bgh lo pide automáticamente.

Para que ande desde afuera, en el router redirigí el **443 (TCP)** externo al
puerto HTTPS del host (`https_addr`, default `:8443`; `bgh init` lo pregunta).
Probado con Let's Encrypt staging detrás de un router doméstico: el
certificado sale en ~20 s por TLS-ALPN-01.

```bash
bgh start                                  # HTTPS si encuentra la IPv4 pública
bgh start --https --https-name 1.2.3.4     # IP o dominio explícitos (y error si no sale)
bgh start --no-https
# relay: termina TLS y manda HTTP por el túnel (que ya va cifrado)
bgh relay --listen :80 --tunnel :7000 --token X --https --https-name 1.2.3.4
```

- La IP sale del diagnóstico de red: la IPv4 pública si se probó alcanzable,
  o si no se pudo probar y no hay CGNAT ni doble NAT. La IPv6 no se usa sola.
- Desafíos: TLS-ALPN-01 en el puerto HTTPS (Let's Encrypt entra por el 443)
  y HTTP-01 en el puerto HTTP del host si el 80 de afuera llega ahí.
- Con el certificado vigente, quien entra por HTTP a la dirección pública
  va redirigido a `https://IP`. Los de la red local siguen por HTTP, y no se
  redirigen `/api`, `/ws` ni `/.well-known`.
- Si el certificado no sale, todo sigue por HTTP, el cartel lo avisa y se
  reintenta solo. Si el puerto HTTPS está ocupado, se sigue sin HTTPS. Los
  certificados quedan en `<datos>/certs`.
- `--acme-staging` usa el entorno de prueba de Let's Encrypt; `--acme-ca`
  otra CA; `--acme-email` para avisos. En el config: `https`, `https_addr`,
  `https_names`, `acme_ca`, `acme_email`.
- Los tests corren contra Pebble (la CA de prueba de Let's Encrypt) dentro
  del proceso, incluido un NAT simulado; `BGH_ACME_CA_ROOT` permite confiar
  en una CA de prueba.

### Sala por WebSocket (`/ws`)

Una sola sala por host (D-16). El front abre un WebSocket por pestaña en
`/ws` (hace falta sesión; un `Origin` distinto del host se rechaza con 403).
Los mensajes son JSON con un campo `t` y están definidos en
`boardgame-sdk/packages/protocol/src/ws.ts`.

- Fases: `lobby → installing → configuring → playing → results`, y
  `admin.abort` vuelve al lobby desde cualquiera.
- Miembros con estado online; un usuario puede tener varias pestañas. Si se
  corta y vuelve, recupera su asiento y recibe el estado de la partida.
- Chat: hasta 500 caracteres, 5 mensajes de ráfaga y uno por segundo después;
  los que llegan reciben los últimos 50. No deja pasar texto curseado (letras
  con acentos apilados o tachadas) ni carteles de líneas y bloques.
- Asientos (`seat.take` con color opcional, `seat.leave`) mientras se
  configura; colores y opciones se validan contra el manifest del juego.
- Partidas guardadas: `admin.loadMatch` prepara una (la sala queda en
  `configuring` con `saved` y sus lugares), `admin.assignSeat` cambia quién va
  en cada lugar, `admin.start` la sigue y `admin.saveAndLeave` deja la actual
  guardada y vuelve al lobby.
- `admin.removePlayer` saca de la partida en curso a un jugador desconectado,
  si el juego lo permite (`canRemove` en el estado de la sala). Su lugar queda
  con su nombre y `left`; si vuelve, entra a mirar. No se puede deshacer.
- Al empezar, los asientos se renumeran 0..n-1 y los jugadores son `p1..pn`.
  Cada conexión recibe solo su vista (`match.state`); los espectadores, la
  vista pública.
- Cada conexión tiene su cola de envío: un cliente lento se desconecta en vez
  de frenar a los demás. Ping cada 30 s y timeouts de escritura.

### Motor de partidas (`internal/gameengine`)

Las reglas de cada juego son un `logic.js` (ver `logic.ts` del SDK) que corre
en el host con [goja](https://github.com/dop251/goja), JavaScript en Go puro.

- Cada partida tiene su propio intérprete. No hay `require`, red, disco ni
  timers; `console.*` solo va al log del host. `Math.random`, `Date.now` y
  `new Date()` sin argumentos tiran error: la lógica tiene que ser
  determinística.
- Cada llamada (`setup`, `move`, `view`, `status`) tiene un límite de 500 ms
  (se corta con `Interrupt`), una pila máxima y un tope de 1 MiB para el JSON
  del estado o la vista.
- `ctx.random` lo da el host: ChaCha8 (`math/rand/v2`) con una semilla por
  partida. Solo las jugadas aceptadas consumen aleatoriedad (si una se
  rechaza, el generador vuelve atrás), así la semilla más la lista de jugadas
  reproducen la partida exacta.
- Se guarda en la base (`matches`, `match_moves`) después de cada jugada
  aceptada, así que apagar el host no pierde nada.
- La sala valida que el que mueve sea un jugador activo según `status`. Si el
  juego pone `adminMoves` en su `status`, deja pasar también al admin, aunque
  no le toque o no juegue (`null` en `move`): sirve para tirar los dados de quien
  no está. `ctx.admin` lo pone el servidor en `move` y `view`, y con eso las
  reglas deciden qué le aceptan.
- `remove(state, jugador, ctx)` es opcional: saca a un jugador y la partida
  sigue sin él. Queda en `match_moves` como `{"type":"host.remove"}`.
- Cada conexión recibe `view(state, suJugador)`; los espectadores,
  `view(state, null)`.

### Partidas guardadas

Puede haber varias por juego. Las maneja solo el admin:

- "Guardar y salir" deja la partida para otro día; "Terminar sin guardar" la da
  por perdida. Si se apaga el host en plena partida, al arrancar queda
  preparada en la Sala.
- Al elegir un juego, la Sala muestra sus partidas guardadas, cada una con los
  jugadores y la fecha en que se jugó, para cargar una o borrarla.
- Se sigue solo con la misma cantidad de jugadores que tenía, todos conectados.
  Los que el admin sacó no cuentan.
  Vale para todos los juegos.
- Quien entra con el mismo usuario o el mismo nombre va solo a su lugar. El
  admin puede poner a cualquiera en cualquier lugar; el que él tocó ya no se
  asigna solo.
- Sigue con la versión del juego con la que se jugaba, aunque haya una más
  nueva instalada. Por eso al borrar esa versión, o al actualizar el juego, se
  pierden sus partidas: el panel las muestra y pide confirmarlo.

API de admin: `GET /api/admin/matches?game=usuario/repo` y
`DELETE /api/admin/matches/{id}` (409 si está abierta en la sala).

### Instalar juegos (`internal/installer`)

El admin elige un juego con `admin.chooseGame` poniendo `usuario/repo` o la URL
de GitHub (también `.../releases/tag/v1.2.0`). En la Sala, los juegos ya
instalados aparecen en una lista: elegir uno manda su repo y su tag, así que no
se le pide nada a GitHub. Se puede cambiar de juego en el lobby, mientras se
configura (se sueltan los asientos) o al terminar una partida. El host:

1. Pide el release a la API de GitHub (`latest` o el tag), sin login. Con la
   variable `GITHUB_TOKEN` usa ese token: sube el límite de pedidos y permite
   instalar desde repos privados (alcanza un token fine-grained de solo
   lectura con "Contents: read").
2. Si esa versión ya está instalada, la usa sin bajar nada.
3. Baja un `.zip` del release (prueba primero los que se llaman `*boardgame*`
   o como el repo) con tope de 50 MB, y guarda su SHA-256.
4. Lo descomprime con controles: nada de rutas absolutas, `..`, `\`, `C:`,
   enlaces simbólicos ni archivos especiales; tope de 2000 archivos y 200 MB
   descomprimidos, contando los bytes reales.
5. Valida `boardgame.json` en la raíz (`hostApi` tiene que ser `"1"`), que
   `logic` y `client` existan y que la versión coincida con el tag (sin `v`).
6. Lo deja en `DATA/games/USUARIO/REPO/VERSION/` y lo anota en la tabla `games`.

La sala avisa el progreso con `installProgress`. La primera vez que aparece un
autor (un `usuario` de GitHub sin juegos instalados) responde el error
`new_author` con `author`; el front pregunta y reintenta con
`confirmNewAuthor: true`. Su código va a correr en este host.

El front de cada juego se sirve en `/games/USUARIO/REPO/VERSION/...` con:

- `Content-Security-Policy` con `sandbox allow-scripts` (origen opaco), recursos
  solo de esa carpeta (se nombra el origen del host, porque `'self'` no anda
  desde un origen opaco), `connect-src 'none'` y `frame-ancestors 'self'`.
- `X-Content-Type-Options: nosniff`, sin listados de carpetas.

Para autores de juegos: `bgh validate dist/` (o el `.zip` del release) hace
los mismos controles que la instalación y además carga `logic.js` en goja y
corre `setup`, `view` y `status` para cada cantidad de jugadores.

API de admin: `GET /api/admin/games` (instalados, con `inUse` y sus
partidas sin terminar en `matches`; de cada juego, la versión más nueva
primero), `DELETE /api/admin/games/{id}` y `POST /api/admin/games/{id}/update`.
Los dos últimos responden 409 si se perdería alguna partida que no está en
`?deleteMatches=ID,ID`. Si la sala usaba esa versión, vuelve al inicio.

## Front (`web/`)

React + TypeScript con Vite, en español y pensado para celular. Pantallas:
login, `/join/TOKEN` (entrar con apodo), sala (miembros, chat, asientos y
colores), panel del admin (elegir juego, opciones, empezar o cancelar,
invitaciones con link y QR, usuarios, juegos instalados, dirección del host con
QR), partida y resultado. En la partida el chat se puede minimizar: el juego
ocupa todo el ancho y arriba queda un botón con los mensajes sin leer.

La UI de cada juego corre en un `<iframe sandbox="allow-scripts">`: origen
opaco, sin cookies ni acceso a la API; sí puede pedir pantalla completa. La
página del host hace de puente (`web/src/bridge.ts`): solo acepta mensajes de la
ventana de ese iframe que pasen `isGameToHost`, reenvía las jugadas por `/ws` y
le manda `init`, `state` y `moveResult`. El WebSocket se reconecta solo, con espera creciente.

Requiere Node 20+.

```bash
cd web && npm ci
npm run dev                  # Vite en :5173 con proxy al host (BGH_TARGET, por defecto http://localhost:8080)
npm test                     # vitest: puente y reconexión
bash scripts/build-web.sh    # tests + build a web/dist (commitearlo)
```

Para desarrollo, `bgh start` corre aparte y se abre `http://localhost:5173`.

El protocolo (`web/src/protocol`) es una copia de
`boardgame-sdk/packages/protocol/src`: después de cambiarlo en el SDK, correr
`bash scripts/sync-protocol.sh` (con `SDK=ruta` si el SDK no está al lado).
Cuando `@boardgames/protocol` se publique en npm se puede reemplazar la copia
por la dependencia; publicarlo es una decisión pendiente.

El servidor devuelve `index.html` para cualquier ruta que no sea un archivo ni
`/api`, `/games`, `/ws` o `/.well-known`, con una CSP propia
(`frame-ancestors 'none'`).

Para probar el instalador contra otra API (p. ej. una falsa), `BGH_GITHUB_API`
cambia la URL base de la API de GitHub.

## Estructura

```
cmd/bgh/            subcomandos (init, start, admin, netcheck, probe, relay, service, validate, version)
internal/server/    router chi, API, front embebido
internal/auth/      contraseñas argon2id, sesiones, límite de intentos, roles
internal/db/        SQLite + GORM, migraciones goose embebidas
internal/config/    config.toml
internal/netcheck/  diagnóstico de red y probe
internal/netinfo/   cartel de IP y datos de /api/netinfo
internal/room/      sala única: miembros, chat, asientos, fases, WebSocket
internal/game/      manifest de juegos y tipos comunes del protocolo
internal/gameengine/ reglas con goja, partidas guardadas y retomables
internal/installer/ juegos desde GitHub Releases, zip seguro, /games
internal/version/   versión del binario y del protocolo (hostApi)
internal/service/   unidad de systemd para `bgh service`
internal/relay/     modo relay: túnel TLS + yamux, `bgh relay`
internal/tlsauto/   certificados de Let's Encrypt (también para IPs) con certmagic
web/                front en React (Vite); web/dist queda embebido en el binario
scripts/            build.sh, build-web.sh, sync-protocol.sh, test-install.sh
install.sh          instalador desde GitHub Releases
Dockerfile, docker-compose.yml   imagen opcional
```

## Pendiente

- Respaldo con servicios públicos de port check y heurística de traceroute.
