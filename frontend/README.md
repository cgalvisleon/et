# frontend

Servidor seguro de un SPA construido detrás del apigateway de et (F-87). La fase 1 (servir el `dist` embebido, los
headers de seguridad, el registro en el gateway por NATS y el proxy BFF restringido con la llave del servicio) está
resumida en `et/CLAUDE.md` y `doc/COMPONENT_CATALOG.md`. Este documento es la **fase 2: la sesión BFF**.

## Fase 2: sesión BFF

### Objetivo

El JWT sale del navegador. El servidor de cada app actúa de BFF (*backend for frontend*): el navegador solo tiene una
cookie `HttpOnly; Secure; SameSite=Strict` firmada con un id de sesión; la sesión vive en Redis con el token del backend
(cifrada); el proxy del BFF agrega `Authorization: Bearer <token>` hacia la plataforma y nunca lo devuelve. Un XSS (o un
plugin malicioso) ya no puede leer ni exfiltrar el token: a lo sumo actúa con la sesión mientras la página está abierta.

Reparto (pregunta 1 de F-87 y aclaración del usuario del 2026-12-24):

- **`et/frontend`**: el mecanismo genérico y reutilizable (cookie firmada, almacén, CSRF, `Origin`, límites, rutas
  `/auth/*`, proxy con el token de la sesión) y la interfaz `Authenticator`. No sabe nada de core-studio.
- **El servidor de cada app** (en ilumina, `clientapp/cmd`, el BFF de producción): compone y configura `et/frontend` e
  implementa el `Authenticator` por HTTP contra las rutas de autenticación de «la plataforma» (cstudio en local,
  tenancy de core-studio desplegado). Ya no hay SDK público de core-studio (F-88).
- **Solo en producción**. En desarrollo la app corre con el dev server de Vite directo contra cstudio, en modo `token`,
  sin BFF. El Desk funciona en los dos modos por configuración.

### Modos

| Modo | Qué hace | Dónde |
|---|---|---|
| `token` (por omisión) | Lo de la fase 1: el navegador guarda su token y llama a la API con `Authorization`. `Config.Session` se ignora: no se monta ninguna ruta de sesión. | Desarrollo (Vite) y las apps que aún no migran |
| `session` | El BFF: cookie, sesión en Redis, `/auth/*` propias y el proxy a la plataforma con el token de la sesión. | Producción (la imagen de la app) |

`-auth_mode`/`AUTH_MODE` > `Config.Mode` > `token`. Así se migra app por app: el mismo binario cambia de modo por una
variable del Deployment, y un Desk que aún no sabe del modo `session` sigue funcionando con `token`.

### Flujo

```
navegador                         BFF (et/frontend + Authenticator)              plataforma (cstudio / tenancy)
---------                         ---------------------------------              ------------------------------
POST <app>/auth/signin  ───────▶  Origin ✓, JSON ✓, límite IP y cuenta ✓
{username, password}              device = web-<aleatorio> (uno por sesión)
                                  Authenticator.Signin  ─────────────────────▶  POST /auth/signin {app, device, …}
                                                         ◀─────────────────────  {token temporal (1 min), user}
                                  sesión nueva PENDIENTE (TTL 2 min), id nuevo,
                                  CSRF nuevo; guarda el token cifrado
◀── Set-Cookie sid (HttpOnly…)    {authenticated, pending: true, public: {user}, csrf}
GET  <app>/api/<svc>/profile ──▶  cookie ✓ → Authorization: Bearer temporal ─▶  GET /profile (tenants, config.profile_id)
POST <app>/auth/access ────────▶  Origin ✓, cookie ✓, X-CSRF-Token ✓
{profile_id}                      Authenticator.Access  ─────────────────────▶  POST /auth/access (Bearer temporal)
                                                         ◀─────────────────────  {token de acceso (30 días), profile_id…}
                                  la sesión anterior se borra; id y CSRF nuevos
◀── Set-Cookie sid (otro valor)   {authenticated, pending: false, profile_id, public, csrf}
GET|POST… <app>/api/<svc>/… ───▶  cookie ✓ (+ CSRF y Origin si escribe)
                                  renovación deslizante; Bearer acceso ──────▶  la ruta
◀── la respuesta (sin el token)   ◀────────────────────────────────────────────
POST <app>/auth/signout ───────▶  Origin ✓, CSRF ✓ → Authenticator.Signout ──▶  POST /auth/signout (invalida el token)
◀── Set-Cookie sid=; Max-Age=0    la sesión se borra
```

- **Cambio de perfil** (otro tenant · team sin cerrar sesión): el mismo `POST /auth/access`; `/auth/access` de la
  plataforma acepta el token temporal o el de acceso. Cada `access` rota el id de la sesión y el CSRF (anti *session
  fixation*): la cookie anterior deja de valer.
- **Renovación**: la sesión expira tras `SESSION_IDLE` sin uso (30 min) y, en cualquier caso, `SESSION_MAX` después del
  signin (12 h); cada uso la renueva (TTL deslizante; se reescribe en el almacén como mucho cada minuto). El token se
  renueva con `Authenticator.Refresh` cuando le queda menos de `SESSION_REFRESH` (5 min) —por la expiración que dio el
  `Grant` o, si no la dio, el `exp` del JWT—, con un candado corto por sesión para que dos réplicas no lo renueven a la
  vez (la plataforma guarda un solo token por app · device · usuario: el segundo invalidaría al primero).
- **Expiración e invalidación**: una sesión vencida, una cookie con firma mala o una sesión que ya no está en el
  almacén responden 401 (y borran la cookie); si la plataforma responde 401 a una petición del proxy (token revocado,
  base reiniciada), el BFF borra la sesión y responde 401: el Desk vuelve al signin. `signout` invalida el token en la
  plataforma; si la plataforma no responde, la sesión se borra igual (el token queda vivo hasta su `exp`: lo registra el
  log).

### Rutas del BFF

Bajo la base de la app (`<Path>`, p. ej. `/app/ilumina`), con `Session.Prefix` (`/auth`) y `Session.Proxy.Prefix` (`/api`):

| Ruta | Qué hace | Requisitos |
|---|---|---|
| `GET <Path>/auth/session` | `{authenticated, pending, profile_id, public, csrf, expires_at}` o `{authenticated: false}`; la renueva | — |
| `POST <Path>/auth/signin` | credenciales → sesión pendiente (o completa, si el `Grant` no es `Pending`) | `Origin` de la lista, JSON, límite por IP y por cuenta |
| `POST <Path>/auth/access` | `{profile_id}` → la sesión con el token del perfil | sesión, `Origin`, `X-CSRF-Token` |
| `POST <Path>/auth/signout` | invalida el token y borra la sesión | `Origin`; con sesión, `X-CSRF-Token` |
| `* <Path>/api/<ruta>` | proxy a `<Upstream><ruta>` con `Authorization: Bearer <token de la sesión>` | sesión; `Origin` y CSRF al escribir |

Todas las respuestas llevan `Cache-Control: no-store` y la forma `{ok, result}` del Desk. Se publican en el gateway como
las de la fase 1 (`PushApiGateway`, también `<Path>/api/*` con el comodín de `ettp/v2`).

El proxy de la sesión es el `Proxy` de la fase 1 con dos agregados: **rutas comodín** (`{Method: "*", Path:
"/ilumina/*"}`: cualquier método y el resto de la ruta, cada segmento revisado) y **`Deny`** (rutas que nunca se
reenvían, antes de la lista: `/{svc}/auth/*`, porque las de autenticación de la plataforma devuelven tokens o, como
`/auth/events`, credenciales). La plataforma sigue autorizando cada ruta; el BFF solo agrega el token. Lo demás de la
fase 1 aplica igual: solo los headers de la lista (nunca el `Authorization` o la `Cookie` del navegador), cuerpo y query
con límite, límites por IP y grupo, upstream ≥ 500 → 502 genérico, redirecciones no seguidas.

**El token nunca sale**: la vista de la sesión no lo tiene (las claves `token`, `access_token`, `refresh_token`,
`id_token`, `password` y `secret` se quitan de `Grant.Public` a cualquier profundidad), los headers de respuesta son
los de la lista y se descarta el que contenga el token, y el cuerpo del proxy pasa por `copyWithout`: retiene los
últimos `len(token)-1` bytes de cada lectura y, si el token aparece, corta la respuesta (`http.ErrAbortHandler`) sin
haber enviado ni su primer byte. Los logs tienen la ruta, el estado y el motivo; nunca el cuerpo, el token ni la cookie.

### Cookie y almacén

- Cookie `__Host-sid` (app en la raíz) o `__Secure-sid` (bajo `/app/<app>`, `Path=<Path>`: cada app tiene su propia
  sesión aunque compartan dominio), `HttpOnly`, `Secure`, `SameSite=Strict`, `Max-Age` = el TTL. El valor es
  `<id>.<firma>`: 32 bytes aleatorios y su HMAC-SHA256 con una clave derivada de `SESSION_SECRET` (≥ 32 bytes; se valida
  en tiempo constante). Rotación: el secreto nuevo en `SESSION_SECRET` y el de antes en `SESSION_SECRET_PREVIOUS`
  (solo para leer) hasta que venzan las sesiones (`SESSION_MAX`).
- Almacén: clave `frontend:session:<Name>:<sha256(id)>` (un volcado de Redis no da cookies) y valor cifrado con
  AES-256-GCM (clave derivada del secreto, la clave del almacén como dato asociado). `CacheStore()` (Redis de et/cache,
  por omisión: el servidor lo carga en `Listen` y `/readyz` lo revisa) o `MemoryStore()` (una réplica o una prueba).
- `SESSION_INSECURE=true` quita `Secure` y el prefijo: solo para http en un laboratorio. Nunca en producción.

### CSRF: token en la sesión (sincronizador)

Se usa un **token CSRF guardado en la sesión** (patrón sincronizador), no *double-submit*:

- El BFF ya tiene un almacén de sesiones: el token vive junto a ella, se genera con cada sesión (signin y access lo
  rotan) y se compara en tiempo constante con `X-CSRF-Token`.
- *Double-submit* necesita una segunda cookie legible por JavaScript y es débil ante la inyección de cookies desde un
  subdominio o un http hermano; aquí no hace falta ninguna cookie legible.
- El navegador lo recibe en el cuerpo de `signin`, `access` y `GET /auth/session` (lo guarda en memoria, nunca en
  `localStorage`); un XSS podría leerlo, pero un XSS ya actúa con la sesión: CSRF protege de *otros sitios*, no de un
  script propio.

Defensa en capas en las escrituras: `SameSite=Strict`, `Origin` obligatorio y de la lista (`ORIGINS`),
`Sec-Fetch-Site: cross-site` rechazado y `Content-Type: application/json` en las rutas del BFF (un formulario de otro
sitio no puede mandarlo sin *preflight*). El signin, sin sesión previa, se protege con `Origin` + JSON (*login CSRF*).

### Límites

Signin: `SIGNIN_LIMIT_REQUESTS` por IP en `SIGNIN_LIMIT_WINDOW` (10 en 15 min) y `Session.AccountLimit` por cuenta (el
campo `AccountField`, `username`, en minúsculas y con hash: 5 en 15 min), con el `Limiter` de la fase 1
(`CacheLimiter()` con varias réplicas). La IP es la de `remoteAddr` (X-Forwarded-For desde la derecha con
`TRUSTED_PROXY_HOPS`).

### NATS por websocket (propuesta; no implementado en la parte 1)

Hoy `GET /auth/events` entrega al navegador la URL de NATS y **el usuario y la contraseña** del servidor (los de
`NATS_USER`/`NATS_PASSWORD` de cstudio y de core-studio), y el Desk se conecta con `wsconnect`. Es peor que el JWT: es
una credencial larga, compartida y con permisos de publicar. En el modo `session`, el proxy niega `/{svc}/auth/events`
(`Deny`). Dos opciones para cerrarlo (pregunta para el usuario):

1. **Eventos por el BFF (SSE)** — recomendada. El BFF, que ya está conectado a NATS con sus credenciales del Secret,
   expone `GET <Path>/auth/events/stream` (Server-Sent Events con la cookie) y `POST <Path>/auth/events/subscribe
   {subjects}`; se suscribe en el servidor solo a los temas que permite la sesión (los da el `Authenticator`, p. ej.
   `cstudio.<esquema>.<tabla>.*` del tenant) y reenvía los mensajes. El navegador nunca ve credenciales de NATS, la CSP
   pierde el `connect-src` del websocket y el NATS deja de exponerse al exterior. Cambios: en la plataforma, `/auth/events`
   pasa a dar **qué temas** puede escuchar el token (sin usuario ni contraseña) para que el BFF lo consulte; en el Desk,
   el `eventsStore` cambia `wsconnect` por `EventSource` con la misma API (`subscribe`, `flush`, estados). El
   `ettp/v2` ya copia un `text/event-stream` con *flush* en cada lectura en las rutas estáticas; hay que comprobar que el
   proxy de API del gateway (`handlerApi`, `io.Copy`) no lo almacena (si lo hace, se agrega el *flush*).
2. **Credenciales efímeras de NATS**. La plataforma emite por sesión un JWT de usuario NATS (cuentas descentralizadas o
   *auth callout*) con solo `subscribe` sobre los temas del tenant y vida corta; el navegador sigue con `wsconnect`.
   Cambios mayores en la plataforma (operador/cuenta NATS, firma de JWT de usuario, configuración del servidor) y el
   navegador vuelve a tener una credencial, aunque limitada.

### La app móvil

La app móvil no usa cookies: sigue con `Authorization: Bearer` directo a la plataforma (por el gateway), como hoy. Es
aceptable porque el riesgo que cierra el BFF es el del navegador (un XSS o un plugin de terceros leyendo
`localStorage`); una app nativa guarda el token en el almacén seguro del sistema (Keychain, Keystore), no carga scripts
de terceros en el contexto que tiene el token y no envía credenciales ambientales (no hay CSRF). La plataforma sigue
aceptando el bearer; el BFF es solo un cliente más. Mejora futura: tokens de acceso cortos con renovación para el móvil.

### Lo que el Desk tiene que cambiar (parte 2, F-87 tarea 10)

El Desk (`core-library/packages/desk`) debe funcionar en los dos modos por configuración (`setDeskEnviroment`):

- **Configuración**: `AuthMode: "token" | "session"` (de `VITE_AUTH_MODE` en dev, `token`; en producción la imagen lo
  inyecta como `session`), `ApiURL` relativa (`<base>/api`) y `AuthURL` (`<base>/auth`) en `session`.
- **Cliente http** (`common/lib/http.ts`): en `session`, `credentials: "same-origin"`, sin `Authorization` (`authHeader`
  devuelve `{}`; las teselas de mapa que lo usan pasan a ir por el proxy), `X-CSRF-Token` en cada escritura y el 401
  expira la sesión (hoy solo si había `Authorization`).
- **Almacenamiento** (`common/store/sessionStore.ts`): en `session`, nada de `token` en `localStorage` (solo user,
  tenants y profileId, o nada: se rehidrata con `GET /auth/session` al arrancar); `isReady` = `authenticated && !pending`;
  `signin` → `POST /auth/signin`, `GET /profile` por el proxy y `POST /auth/access`; `access` (cambio de perfil) →
  `POST /auth/access`; `signout` → `POST /auth/signout`. `sessionApi` (`common/api/sessionApi.ts`) elige las rutas por
  modo.
- **NATS** (`common/store/eventsStore.ts`, `common/api/eventsApi.ts`): según la opción elegida (SSE por el BFF o
  credenciales efímeras).
- **La clientapp**: `src/pages/desk/deskServices.ts` (el modo y las URL), `src/pages/start/StartedGate.tsx` (en
  `session` consulta `GET <base>/api/ilumina/version`, que `clientapp/cmd` declara pública: `Route.Public`, sin sesión
  ni token), `src/pages/start/Register.tsx` (`POST /init` es público y de una sola vez: hoy va directo a cstudio; en
  producción no pasa por el BFF —pregunta abierta: una ruta pública más o hacerlo desde la consola—). Recuperar la contraseña, invitaciones y `/auth/me` de tenancy: rutas públicas que el BFF reenvía sin
  sesión.
- **Pruebas**: ningún token en `localStorage` ni en el bundle (`grep` del `dist` y una prueba e2e que inspecciona
  `localStorage` y las respuestas).

### Configuración

Precedencia: flag > variable > código > omisión. Con `EnvPrefix`, cada variable lleva el prefijo.

| Variable | Omisión | Qué es |
|---|---|---|
| `-auth_mode` / `AUTH_MODE` | `token` | `token` o `session` |
| `SESSION_SECRET` | — (obligatoria en `session`, ≥ 32 bytes) | firma la cookie y cifra la sesión; solo del entorno/Secret |
| `SESSION_SECRET_PREVIOUS` | — | el secreto de antes de una rotación (solo lee) |
| `SESSION_COOKIE` | `sid` | nombre (sin `__`; el prefijo lo pone el servidor) |
| `SESSION_INSECURE` | `false` | sin `Secure` (solo http de laboratorio) |
| `SESSION_IDLE` | `30m` | expiración sin uso (deslizante) |
| `SESSION_MAX` | `12h` | expiración absoluta desde el signin |
| `SESSION_PENDING` | `2m` | una sesión sin perfil elegido |
| `SESSION_REFRESH` | `5m` | cuánto antes de su `exp` se renueva el token |
| `SIGNIN_LIMIT_REQUESTS` / `SIGNIN_LIMIT_WINDOW` | `10` / `15m` | signins por IP |
| `ORIGINS` | — (obligatoria en `session`) | orígenes desde los que escribe el navegador |
| `TRUSTED_PROXY_HOPS` | `1` | como en la fase 1 |
| `API_URL` | `Session.Proxy.Upstream` | el upstream del proxy de la sesión |
| `REDIS_HOST`, `REDIS_PASSWORD`, `REDIS_DB` | — | el almacén por omisión (et/cache) |

### API

```go
srv, err := frontend.New(frontend.Config{
    Name: "ilumina-web", Path: "/app/ilumina", Port: 3530, Dist: dist,
    Mode: frontend.ModeToken, // AUTH_MODE=session lo cambia
    Session: &frontend.Session{
        Authenticator: myPlatform, // Signin, Access, Refresh, Signout
        Store:         frontend.CacheStore(),
        Limiter:       frontend.CacheLimiter(),
        Proxy: &frontend.Proxy{
            Upstream: "http://cstudio:3620/api",
            Routes:   []frontend.Route{{Method: "*", Path: "/ilumina/*"}},
            Deny:     []string{"/{svc}/auth/*"},
        },
    },
})
```

- `Mode`, `ModeToken`, `ModeSession`, `Server.Mode()`.
- `Session` (la configuración), `Authenticator`, `SigninInput`, `AccessInput`, `Grant`, `AuthError`/`NewAuthError` (lo
  que el navegador puede leer: 400, 401, 403, 404, 409, 422, 423, 429; cualquier otro error es un 502 genérico).
- `SessionStore` (`Get`, `Set`, `Delete`, `Lock`), `CacheStore()`, `MemoryStore()`.
- `CSRFHeader` (`X-CSRF-Token`), `TokenExpiry(token)` (el `exp` de un JWT, sin verificar).
- `Proxy.Deny` y las rutas comodín (`*` al final, `Method: "*"`) sirven también en el proxy de la llave (fase 1);
  `Route.Public` (solo en el proxy de la sesión) reenvía una ruta sin sesión ni token (va antes del comodín).

### Pruebas

`go test ./frontend/` (sin red; `session_test.go`): el flujo completo (signin pendiente, `/profile` con el token
temporal, `access` con rotación del id y del CSRF, la cookie de antes inválida, lectura y escritura por el proxy, un
`Authorization` falso del navegador ignorado, `/auth/*` de la plataforma negadas, signout que invalida en la plataforma),
`Origin` y `Sec-Fetch-Site`, expiración (pendiente, sin uso con renovación deslizante, absoluta), renovación del token,
un 401 de la plataforma que cierra la sesión, ningún token en cuerpos ni headers (incluido el corte de una respuesta que
lo trae), cookie alterada, rotación del secreto, el almacén cifrado, límites por IP y por cuenta, la configuración
inválida y el modo `token` intacto (sin rutas de sesión). `FRONTEND_TEST_REDIS=<host:puerto>` corre además
`TestSessionRedis` contra un Redis real.
