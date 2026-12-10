# StockCount Tenant Console

One web console to set up a new client's StockCount / Vantage Suite server: create the client,
connect their Business Central (Vantage Retail), choose the deployment name and the subdomain,
and **Publish**. Publishing starts the client's own stack on this box (database, cache, API,
portal, nginx) at `https://<subdomain>.stockcount.totalretailzw.com`, behind nginx-proxy, with a
Let's Encrypt certificate from acme-companion.

The console itself is at `CONSOLE_DOMAIN` (`https://console.72-60-20-70.sslip.io` until DNS can be
changed, then `https://console.stockcount.totalretailzw.com`).

Code: `console/` (Go, no database: one folder per client under `CONSOLE_HOME/tenants`).
Release and console deploy: `.github/workflows/stockcount_release.yml` (written to
`deploy/console/stockcount_release.yml`: move it into `.github/workflows/` before committing).

## How it works

| Step | What happens |
|---|---|
| New client | Client name, **code** (permanent; the stack is `sc-<code>`), **deployment name** (shown in the app's server setup and the portal), **address**: a subdomain of `stockcount.totalretailzw.com`, or a **full address** that already points at the box. |
| Business Central | The client's **Entra tenant** (id or domain) and **environment** → *Look up companies* lists the companies (standard API `companies`) → pick one → the console checks the **Vantage Retail** API answers there (`retailStores`) and shows the stores. |
| App registration | By default the **Total Retail app** from *Settings* (one multi-tenant app; the client's admin consents to it once). A client can have its own client id + secret instead. |
| Publish | Checks the release images, the nginx-proxy network, that no other stack serves the name, DNS, and Business Central; writes the stack (`stack/docker-compose.yml`, `stack/.env`, mode 600); `docker compose up -d`; waits for the API; reads `/api/v1/system/info`; on the **first** publish sets a random portal `admin` password (shown once); then checks HTTPS (the first certificate can take a minute or two). |
| Day to day | Containers and their health, logs, stop / start, new portal admin password, **Update all to <release>**, take down (data kept), delete (data gone). |

Secrets: each client's database, cache, JWT and OTP secrets are generated once (`secrets.env`)
and never change. Client secrets and SMS keys are stored on the box only (files mode 600) and
are never sent back to the browser.

## Addresses without DNS changes

A client's address must resolve to the box (72.60.20.70) before acme-companion can get its
certificate (HTTP-01). Names that already do, with no DNS work:

| Name | Use |
|---|---|
| `stockcount.totalretailzw.com` | Has an A record to the box and nothing serves it today: **one** client can have it (Full address). |
| `<code>.72-60-20-70.sslip.io` | sslip.io answers any `<anything>.<ip-with-dashes>.sslip.io` with that IP, so these work at once and get real Let's Encrypt certificates. Use them for further clients (and the console) until DNS can be set. |
| `maflam.stockcount.totalretailzw.com`, `maflam.stockcount-test.totalretailzw.com` | Maflam's GitHub-deployed stacks (the console refuses a name another stack serves). |

Moving a client to a proper name later: change its address, Publish again, and point the devices'
server setup at the new address (the old one stops answering).

## One-time setup

1. **DNS** (when possible): an A record `*.stockcount.totalretailzw.com` → 72.60.20.70, then use
   subdomains and set `CONSOLE_DOMAIN=console.stockcount.totalretailzw.com`. Until then, see above.
2. **Total Retail app registration** (Entra, Total Retail's tenant): *Accounts in any organizational
   directory* (multi-tenant), a client secret, API permission *Dynamics 365 Business Central →
   Application → API.ReadWrite.All*. Put its client id and secret on the console's **Settings** page.
   For each client: their admin opens the consent link on the Settings page, then in Business Central
   adds the client id under **Microsoft Entra Applications**, *Enabled*, with **Vantage Retail - All**
   and **D365 BASIC** — as for Maflam today.
3. **The box**: as user `dev` (Docker without sudo):
   ```bash
   mkdir -p ~/stockcount && chmod 700 ~/stockcount
   # copy console.env.example there as console.env, chmod 600, fill it in:
   openssl rand -hex 32                     # SESSION_KEY
   ```
   The password hash needs the console image, so fill `CONSOLE_ADMIN_PASSWORD_HASH` after the first
   release run (step 5): `echo 'a-long-password' | docker run --rm -i stockcount-console:<release> hash-password`,
   then run the workflow again (or `docker compose ... up -d`).
4. **GitHub**: an environment **stockcount-box** with secret `SSH_PRIVATE_KEY` (the devtr key) and
   variables `SSH_HOST=72.60.20.70`, `SSH_USER=dev`, `SSH_PORT` (22), `SSH_KNOWN_HOSTS`
   (`ssh-keyscan -H 72.60.20.70`), `CONSOLE_HOME=/home/dev/stockcount`.
5. **Run** Actions → *StockCount release* (it also runs on every push to `main`). It tests, uploads
   the code, builds `stockcount-api|web|proxy|console:<yyyy.mm.dd-sha>` on the box, marks that the
   current release, and (re)starts the console.

## Maflam

Maflam still runs from `maflam_deploy.yml` (projects `maflam-testing`, `maflam-live`). Publishing a
console client on the same subdomain is refused while those stacks serve it. To move Maflam into the
console: create the client (code `maflam`, its BC tenant/environment/company), stop `maflam-live`,
publish, then restore the old database into the new stack:
```bash
docker compose -p maflam-live $(cat .compose-files) exec -T stocktake-db pg_dump -U stocktake -Fc stocktake > maflam.dump
docker compose -p sc-maflam -f ~/stockcount/tenants/maflam/stack/docker-compose.yml \
  --env-file ~/stockcount/tenants/maflam/stack/.env exec -T stocktake-db \
  pg_restore -U stocktake -d stocktake --clean --if-exists < maflam.dump
```
(The restore brings back Maflam's own portal users and passwords.)

## Notes

- Only Vantage (Business Central online) clients for now. LS Central needs its OData URL, company and
  a user, and must be reachable from the box.
- The console has the docker socket: it is as powerful as root on the box. Use a long password; it
  locks an address out for 15 minutes after 5 failed sign-ins.
- Old release images: the workflow keeps the last 5 releases and removes older ones that no stack uses.
