# Panduan Deploy PLN Mobile ke VPS Linux (Ubuntu / Debian)

Server PLN Mobile ini ditulis 100% pakai Go standard library (`zero dependency`), jadi super ringan di VPS Linux (RAM < 30 MB).

---

## Opsi 1: Langsung di VPS Ubuntu/Debian (systemd) — Direkomendasikan

### 1. Install Go & Git di VPS
```bash
sudo apt update && sudo apt install -y git golang-go ca-certificates tzdata
sudo timedatectl set-timezone Asia/Jakarta
```
*(Pastikan Go versi 1.24+. Jika repo apt terlalu lama, install Go dari https://go.dev/dl/)*

### 2. Clone & Build Binary
```bash
sudo useradd -r -m -d /opt/pln-mobile -s /bin/bash pln
sudo su - pln
git clone https://github.com/nurhanifsapto/PLNMobile.git /opt/pln-mobile/repo
cd /opt/pln-mobile/repo
go build -trimpath -ldflags="-s -w" -o /opt/pln-mobile/pln-web .
mkdir -p /opt/pln-mobile/data/go
exit
```

### 3. Migrasi Sesi & Riwayat dari Windows ke VPS (1x saja)
Karena Windows memakai DPAPI dan Linux memakai AES-256-GCM, pindahkan vault-nya lewat perintah `export` / `import`:

**Di PC Windows (PowerShell di folder `c:\Users\Vicimon\PLN`):**
```powershell
# Pastikan pln-web.exe di Windows sedang berhenti dulu, lalu:
.\pln-web.exe export > state.json
scp state.json root@IP_VPS:/tmp/state.json
Remove-Item state.json
```

**Di VPS Linux:**
```bash
sudo mv /tmp/state.json /opt/pln-mobile/state.json
sudo chown pln:pln /opt/pln-mobile/state.json
sudo -u pln bash -c 'cd /opt/pln-mobile && ./pln-web import < state.json && rm -f state.json'
```
Vault baru terenkripsi otomatis dengan AES-256-GCM di `/opt/pln-mobile/data/go/state.enc` (key tersimpan di `data/go/.vault.key` permission `0600`, atau bisa set env `PLN_VAULT_KEY`).

### 4. Jalankan 24/7 pakai `systemd`
```bash
sudo cp /opt/pln-mobile/repo/deploy/pln-mobile.service /etc/systemd/system/pln-mobile.service
sudo systemctl daemon-reload
sudo systemctl enable --now pln-mobile
sudo systemctl status pln-mobile
```

Lihat log realtime:
```bash
journalctl -u pln-mobile -f
```

### 5. Pasang HTTPS (Caddy — Otomatis SSL)
```bash
sudo apt install -y caddy
```
Edit `/etc/caddy/Caddyfile`:
```caddy
pln.domainkamu.com {
    reverse_proxy 127.0.0.1:8787
}
```
Lalu reload:
```bash
sudo systemctl reload caddy
```
*(Kalau belum punya domain dan cuma mau tes lewat IP VPS, ubah `PLN_LISTEN=0.0.0.0:8787` di `/etc/systemd/system/pln-mobile.service`, lalu buka port 8787 di firewall `sudo ufw allow 8787/tcp`.)*

---

## Opsi 2: Pakai Docker

```bash
git clone https://github.com/nurhanifsapto/PLNMobile.git
cd PLNMobile
docker build -t pln-mobile .

# Import vault (sekali saja):
docker run --rm -i -v pln_data:/app/data pln-mobile import < state.json

# Jalankan 24/7:
docker run -d --name pln-mobile --restart unless-stopped \
  -p 8787:8787 \
  -v pln_data:/app/data \
  pln-mobile
```
