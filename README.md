# Boardgames-host

Servidor para jugar juegos de mesa con amigos desde el navegador. Un solo
binario (`bgh`) que sirve el front, la API y el WebSocket en un mismo puerto.

Estado: esqueleto inicial. Funciona `bgh start` (front de muestra, `/api/health`,
cartel de IP) y `bgh netcheck` (diagnóstico de red).

## Compilar

Requiere Go 1.24+.

```bash
bash scripts/build.sh       # bin/bgh
bash scripts/build.sh all   # bin/bgh-linux-amd64 y bin/bgh-linux-arm64
go test ./...
```

## Comandos

```bash
bgh start --addr :8080          # levanta el host y muestra el cartel de IP
bgh start --probe http://mi-vps:7070 --token SECRETO   # + prueba real del puerto con el host corriendo
bgh start --no-netcheck         # sin diagnóstico de red al arrancar
bgh netcheck --port 8080        # ¿IPv4 pública, NAT, CGNAT? ¿IPv6?
bgh netcheck --probe http://mi-vps:7070 --token SECRETO   # + prueba real del puerto
bgh probe --listen :7070 --token SECRETO                  # en una máquina con IP pública
bgh version
```

`bgh netcheck --json` da la salida en JSON y `-v` muestra cada consulta.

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
- Lo mismo está en JSON en `GET /api/netinfo`.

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

## Estructura

```
cmd/bgh/            subcomandos (start, netcheck, probe, version)
internal/server/    router chi, API, front embebido
internal/netcheck/  diagnóstico de red y probe
internal/netinfo/   cartel de IP y datos de /api/netinfo
internal/version/   versión del binario y del protocolo (hostApi)
web/                front embebido (por ahora un index.html de muestra)
```

## Pendiente

- Cartel de IP en el panel admin con botón copiar y QR.
- Base de datos (GORM + SQLite), usuarios, sesiones, invitaciones.
- WebSocket del lobby y de la partida.
- Ejecución de la lógica de juegos con goja.
- Respaldo con servicios públicos de port check y heurística de traceroute.
