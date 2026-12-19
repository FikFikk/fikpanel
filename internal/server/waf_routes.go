package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"fikpanel/internal/waf"
)

var (
	// Cache memori lokal untuk tile peta beserta klien HTTP anti-SSRF tanpa redirect
	wafTileCache   = make(map[string][]byte)
	wafTileCacheMu sync.RWMutex
	wafTileClient  = newSSRFSafeClient(6*time.Second, true, false)
)

// handleGetWAFOverview mengembalikan ringkasan statistik WAF, top IP serangan, dan peta
func (s *Server) handleGetWAFOverview(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	ov, err := s.waf.GetOverview(r.Context())
	if err != nil {
		http.Error(w, `{"error":"gagal memuat data overview WAF: `+err.Error()+`"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":       true,
		"overview": ov,
	})
}

// handleListWAFSites mengembalikan daftar seluruh situs terproteksi WAF
func (s *Server) handleListWAFSites(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	sites, err := s.waf.ListSites(r.Context())
	if err != nil {
		http.Error(w, `{"error":"gagal memuat daftar situs WAF"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":    true,
		"sites": sites,
	})
}

// handleUpdateWAFSite memperbarui parameter proteksi WAF pada satu situs
func (s *Server) handleUpdateWAFSite(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	domain := r.PathValue("domain")
	if domain == "" {
		http.Error(w, `{"error":"nama domain tidak valid"}`, http.StatusBadRequest)
		return
	}

	var req waf.WAFSite
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"payload JSON tidak valid"}`, http.StatusBadRequest)
		return
	}

	req.SiteName = domain
	if err := s.waf.UpdateSite(r.Context(), req); err != nil {
		http.Error(w, `{"error":"gagal memperbarui konfigurasi WAF situs"}`, http.StatusInternalServerError)
		return
	}

	_ = s.store.RecordAudit(r.Context(), "user", "waf.site_update", domain, true, "Memperbarui konfigurasi WAF situs "+domain, nil)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":      true,
		"message": "Konfigurasi WAF situs berhasil diperbarui",
		"site":    req,
	})
}

// handleListWAFRules mengembalikan daftar aturan daftar putih/hitam WAF
func (s *Server) handleListWAFRules(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	ruleType := r.URL.Query().Get("type")
	rules, err := s.waf.ListRules(r.Context(), ruleType)
	if err != nil {
		http.Error(w, `{"error":"gagal memuat aturan WAF"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":    true,
		"rules": rules,
	})
}

// handleAddWAFRule menambahkan aturan filter baru ke sistem WAF
func (s *Server) handleAddWAFRule(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	var req waf.WAFRule
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"payload JSON tidak valid"}`, http.StatusBadRequest)
		return
	}

	if req.RuleType == "" {
		http.Error(w, `{"error":"rule_type wajib diisi"}`, http.StatusBadRequest)
		return
	}

	id, err := s.waf.AddRule(r.Context(), req)
	if err != nil {
		http.Error(w, `{"error":"gagal menyimpan aturan WAF"}`, http.StatusInternalServerError)
		return
	}
	req.ID = id

	_ = s.store.RecordAudit(r.Context(), "user", "waf.rule_add", req.RuleType, true, "Menambahkan aturan WAF "+req.RuleType, nil)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":   true,
		"rule": req,
	})
}

// handleDeleteWAFRule menghapus aturan WAF berdasarkan ID
func (s *Server) handleDeleteWAFRule(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, `{"error":"ID aturan tidak valid"}`, http.StatusBadRequest)
		return
	}

	if err := s.waf.DeleteRule(r.Context(), id); err != nil {
		http.Error(w, `{"error":"gagal menghapus aturan WAF"}`, http.StatusInternalServerError)
		return
	}

	_ = s.store.RecordAudit(r.Context(), "user", "waf.rule_delete", idStr, true, "Menghapus aturan WAF", nil)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok": true,
		"id": id,
	})
}

// handleListWAFEvents mengembalikan riwayat insiden serangan WAF
func (s *Server) handleListWAFEvents(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	limit := 50
	if limStr := r.URL.Query().Get("limit"); limStr != "" {
		if l, err := strconv.Atoi(limStr); err == nil && l > 0 {
			limit = l
		}
	}

	events, err := s.waf.ListEvents(r.Context(), limit)
	if err != nil {
		http.Error(w, `{"error":"gagal memuat daftar insiden WAF"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":     true,
		"events": events,
	})
}

// handleListWAFAccessLogs mengembalikan riwayat seluruh lalu lintas akses HTTP (baik normal maupun serangan) dari berkas log Nginx
func (s *Server) handleListWAFAccessLogs(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	limit := 150
	if limStr := r.URL.Query().Get("limit"); limStr != "" {
		if l, err := strconv.Atoi(limStr); err == nil && l > 0 && l <= 400 {
			limit = l
		}
	}

	logs := s.waf.ListAccessLogs(limit)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":   true,
		"logs": logs,
	})
}

// handleToggleWAFGlobal mengaktifkan atau menonaktifkan proteksi WAF global secara dinamis
func (s *Server) handleToggleWAFGlobal(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"payload JSON tidak valid"}`, http.StatusBadRequest)
		return
	}

	st, err := s.waf.SetGlobalEnabled(r.Context(), req.Enabled)
	if err != nil {
		http.Error(w, `{"error":"gagal mengubah status Global WAF"}`, http.StatusInternalServerError)
		return
	}

	stateStr := "dinonaktifkan"
	if req.Enabled {
		stateStr = "diaktifkan"
	}
	_ = s.store.RecordAudit(r.Context(), "user", "waf.global_toggle", stateStr, true, "Global WAF "+stateStr, nil)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":                 true,
		"waf_global_enabled": req.Enabled,
		"enforcement":        st,
		"message":            "Status Global WAF berhasil " + stateStr,
	})
}

// handleGetWAFEnforcement mengembalikan status sinkronisasi dan pratinjau konfigurasi WAF Nginx aktif
func (s *Server) handleGetWAFEnforcement(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	st, err := s.waf.GetEnforcementStatus(r.Context())
	if err != nil && st == nil {
		http.Error(w, `{"error":"gagal membaca status konfigurasi WAF"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":          true,
		"enforcement": st,
	})
}

// handleSyncWAFEnforcement memaksa penulisan ulang dan validasi aturan WAF ke konfigurasi Nginx
func (s *Server) handleSyncWAFEnforcement(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	st, _ := s.waf.SyncNginxWAFConfig(r.Context())
	_ = s.store.RecordAudit(r.Context(), "user", "waf.sync_nginx", "waf-rules.conf", true, "Menyinkronkan aturan WAF ke Nginx", nil)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":          true,
		"enforcement": st,
		"message":     "Aturan WAF berhasil disinkronkan ke konfigurasi Nginx",
	})
}

// handleClearWAFEvents membersihkan seluruh riwayat insiden serangan WAF
func (s *Server) handleClearWAFEvents(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	if err := s.waf.ClearEvents(r.Context()); err != nil {
		http.Error(w, `{"error":"gagal membersihkan riwayat insiden WAF"}`, http.StatusInternalServerError)
		return
	}

	_ = s.store.RecordAudit(r.Context(), "user", "waf.events_clear", "waf_events", true, "Membersihkan seluruh riwayat insiden WAF", nil)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":      true,
		"message": "Seluruh riwayat insiden serangan WAF berhasil dibersihkan",
	})
}

// handleWAFMapTile melayani proxy dan caching lokal tile peta dunia CartoDB Dark Matter
func (s *Server) handleWAFMapTile(w http.ResponseWriter, r *http.Request) {
	z := strings.TrimSpace(r.PathValue("z"))
	x := strings.TrimSpace(r.PathValue("x"))
	y := strings.TrimSuffix(strings.TrimSpace(r.PathValue("y")), ".png")

	zNum, errZ := strconv.Atoi(z)
	xNum, errX := strconv.Atoi(x)
	yNum, errY := strconv.Atoi(y)
	if errZ != nil || errX != nil || errY != nil || zNum < 0 || zNum > 20 || xNum < 0 || yNum < 0 {
		http.Error(w, `{"error":"parameter koordinat tile tidak valid"}`, http.StatusBadRequest)
		return
	}
	maxTile := 1 << zNum
	if xNum >= maxTile || yNum >= maxTile {
		http.Error(w, `{"error":"parameter koordinat tile di luar batas peta"}`, http.StatusBadRequest)
		return
	}

	cacheKey := fmt.Sprintf("%d/%d/%d", zNum, xNum, yNum)
	// 1. Cek cache memori lokal terlebih dahulu
	wafTileCacheMu.RLock()
	cachedData, exists := wafTileCache[cacheKey]
	wafTileCacheMu.RUnlock()

	if exists && len(cachedData) > 0 {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=2592000, immutable")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Write(cachedData)
		return
	}

	// 2. Upstream Esri World Dark Gray Base (bebas API key, tanpa watermark)
	// Catatan: Format ArcGIS tile adalah /tile/{level}/{row}/{column} -> {z}/{y}/{x} memakai integer tervalidasi
	upstreamURL := fmt.Sprintf("https://services.arcgisonline.com/ArcGIS/rest/services/Canvas/World_Dark_Gray_Base/MapServer/tile/%d/%d/%d", zNum, yNum, xNum)

	// #nosec G704 -- host tetap services.arcgisonline.com dengan koordinat integer tervalidasi & klien anti-SSRF
	req, err := http.NewRequestWithContext(r.Context(), "GET", upstreamURL, nil)
	if err != nil {
		http.Error(w, `{"error":"gagal membuat request tile upstream"}`, http.StatusInternalServerError)
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; FikPanel/"+s.Version()+"; +https://fikpanel.net)")

	// #nosec G704 -- wafTileClient memakai newSSRFSafeClient tanpa redirect ke host tetap Esri
	resp, err := wafTileClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			_ = resp.Body.Close()
			resp = nil
		}
		// Fallback ke OpenStreetMap bila Esri mengalami kendala
		osmURL := fmt.Sprintf("https://tile.openstreetmap.org/%d/%d/%d.png", zNum, xNum, yNum)
		// #nosec G704 -- host tetap tile.openstreetmap.org dengan koordinat integer tervalidasi & klien anti-SSRF
		fallbackReq, _ := http.NewRequestWithContext(r.Context(), "GET", osmURL, nil)
		if fallbackReq != nil {
			fallbackReq.Header.Set("User-Agent", "FikPanel-WAF/"+s.Version()+" (Admin panel map proxy)")
			// #nosec G704 -- wafTileClient memakai newSSRFSafeClient tanpa redirect ke host tetap OSM
			resp, err = wafTileClient.Do(fallbackReq)
		}
	}

	if err != nil || resp == nil || resp.StatusCode != http.StatusOK {
		http.Error(w, `{"error":"gagal mengunduh tile peta"}`, http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		http.Error(w, `{"error":"gagal membaca konten tile"}`, http.StatusInternalServerError)
		return
	}

	// 3. Simpan ke cache memori (dibatasi 1500 tile ~ 3MB RAM agar performa ringan)
	wafTileCacheMu.Lock()
	if len(wafTileCache) > 1500 {
		count := 0
		for k := range wafTileCache {
			delete(wafTileCache, k)
			count++
			if count > 750 {
				break
			}
		}
	}
	wafTileCache[cacheKey] = bodyBytes
	wafTileCacheMu.Unlock()

	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=2592000, immutable")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Write(bodyBytes)
}

// handleAttachWAFVhosts menyisipkan include waf-rules.conf ke seluruh virtual host Nginx yang belum terpasang dengan validasi nginx -t
func (s *Server) handleAttachWAFVhosts(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	modified, st, err := s.waf.AttachAllNginxVhosts(r.Context())
	if err != nil {
		_ = s.store.RecordAudit(r.Context(), "user", "waf.attach_vhosts", "nginx", false, err.Error(), nil)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"ok":          false,
			"error":       err.Error(),
			"enforcement": st,
		})
		return
	}

	msg := fmt.Sprintf("Berhasil memasang aturan WAF ke %d berkas vhost Nginx", modified)
	if modified == 0 {
		msg = "Seluruh berkas vhost Nginx sudah terpasang dengan aturan WAF"
	}
	_ = s.store.RecordAudit(r.Context(), "user", "waf.attach_vhosts", "nginx", true, msg, nil)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":          true,
		"modified":    modified,
		"enforcement": st,
		"message":     msg,
	})
}

// handleGetWAFCVEFeed mengembalikan berita CVE (CISA KEV, GitHub Advisories, kurasi kritis), stack host, dan Virtual Patch
func (s *Server) handleGetWAFCVEFeed(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	forceRefresh := r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true")
	report, err := s.waf.GetCVEFeedReport(r.Context(), forceRefresh)
	if err != nil {
		http.Error(w, `{"error":"gagal memuat feed CVE: `+err.Error()+`"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":     true,
		"report": report,
	})
}

// handleListWAFVirtualPatches mengembalikan daftar seluruh paket Virtual Patch 1-klik beserta status aktifnya
func (s *Server) handleListWAFVirtualPatches(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	patches := s.waf.ListVirtualPatches(r.Context())
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":      true,
		"patches": patches,
	})
}

// handleToggleWAFVirtualPatch mengaktifkan atau menonaktifkan satu paket Virtual Patch CVE dan menyinkronkan ke Nginx
func (s *Server) handleToggleWAFVirtualPatch(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	patchID := strings.TrimSpace(r.PathValue("id"))
	if patchID == "" {
		http.Error(w, `{"error":"ID virtual patch tidak valid"}`, http.StatusBadRequest)
		return
	}

	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"payload JSON tidak valid"}`, http.StatusBadRequest)
		return
	}

	st, err := s.waf.SetVirtualPatchEnabled(r.Context(), patchID, req.Enabled)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"ok":    false,
			"error": err.Error(),
		})
		return
	}

	stateStr := "dinonaktifkan"
	if req.Enabled {
		stateStr = "diaktifkan"
	}
	_ = s.store.RecordAudit(r.Context(), "user", "waf.virtual_patch", patchID, true, "Virtual Patch "+patchID+" "+stateStr, nil)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":          true,
		"patch_id":    patchID,
		"enabled":     req.Enabled,
		"enforcement": st,
		"message":     "Virtual Patch berhasil " + stateStr + " dan disinkronkan ke Nginx",
	})
}

// handleGetWAFAutoBan mengembalikan konfigurasi Auto-Ban IP penyerang berulang
func (s *Server) handleGetWAFAutoBan(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	cfg := s.waf.GetAutoBanConfig(r.Context())
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":      true,
		"autoban": cfg,
	})
}

// handleUpdateWAFAutoBan menyimpan konfigurasi Auto-Ban IP penyerang berulang
func (s *Server) handleUpdateWAFAutoBan(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	var req waf.AutoBanConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"payload JSON tidak valid"}`, http.StatusBadRequest)
		return
	}

	saved, err := s.waf.UpdateAutoBanConfig(r.Context(), req)
	if err != nil {
		http.Error(w, `{"error":"gagal menyimpan konfigurasi Auto-Ban"}`, http.StatusInternalServerError)
		return
	}

	_ = s.store.RecordAudit(r.Context(), "user", "waf.autoban_update", "autoban", true, fmt.Sprintf("Memperbarui Auto-Ban WAF (enabled=%v, threshold=%d/%dm)", saved.Enabled, saved.Threshold, saved.WindowMinutes), nil)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":      true,
		"autoban": saved,
		"message": "Konfigurasi Auto-Ban WAF berhasil disimpan",
	})
}

// handleTestWAFPayload menjalankan simulasi payload terhadap mesin aturan WAF dan Virtual Patch aktif
func (s *Server) handleTestWAFPayload(w http.ResponseWriter, r *http.Request) {
	if s.waf == nil {
		http.Error(w, `{"error":"WAF engine belum diinisialisasi"}`, http.StatusInternalServerError)
		return
	}

	var req waf.PayloadTestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"payload JSON tidak valid"}`, http.StatusBadRequest)
		return
	}

	res := s.waf.TestPayload(r.Context(), req)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":     true,
		"result": res,
	})
}

