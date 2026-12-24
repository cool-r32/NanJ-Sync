package app

import (
	"bytes"
	"compress/gzip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/romtenma/monasync/pkg/store"
	"github.com/romtenma/monasync/pkg/syncxml"
)

const (
	maxSyncCompressedBytes = 16 << 20 // 同期リクエスト圧縮ボディ上限 (16 MiB)
	maxSyncXMLBytes        = 32 << 20 // 同期リクエスト展開後 XML 上限 (32 MiB)
)

func isCrossSiteSyncRequest(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return true
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if strings.EqualFold(origin, "null") {
			return true
		}
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Host == "" || !strings.EqualFold(parsed.Host, r.Host) {
			return true
		}
	}
	return false
}

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	if isCrossSiteSyncRequest(r) {
		log.Printf("同期のクロスサイトリクエストを拒否したで: sec-fetch-site=%q origin=%q host=%q remote=%s",
			r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Origin"), r.Host, r.RemoteAddr)
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}

	username, ok := s.authenticate(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxSyncCompressedBytes)
	bodyReader, closeBody, err := decodeRequestBody(r)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
			return
		}
		log.Printf("同期リクエストの展開あかんかったわ (ユーザー %s): %v", username, err)
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	defer closeBody()
	bodyBytes, err := io.ReadAll(io.LimitReader(bodyReader, maxSyncXMLBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
			return
		}
		log.Printf("同期リクエストの読み取りあかんかったわ (ユーザー %s): %v", username, err)
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if len(bodyBytes) > maxSyncXMLBytes {
		http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
		return
	}
	s.logXML("request", bodyBytes)

	var req syncxml.Request
	if err := xml.NewDecoder(bytes.NewReader(bodyBytes)).Decode(&req); err != nil {
		log.Printf("同期 XML パースあかんかったわ (ユーザー %s): %v", username, err)
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	records, clientState, err := s.store.ReplaceSnapshot(r.Context(), username, req, s.cfg.DailyLimit)
	if err != nil {
		if errors.Is(err, store.ErrSyncLimitExceeded) {
			http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}
		if errors.Is(err, store.ErrInvalidSyncNumber) {
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			return
		}
		log.Printf("同期ストア保存エラーや (ユーザー %s): %v", username, err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	if extra := extractExtraGroups(bodyBytes); extra != "" {
		if err := s.store.SaveExtraGroups(r.Context(), username, extra); err != nil {
			log.Printf("extra groups 保存エラーや (ユーザー %s): %v", username, err)
		}
	}

	response := buildResponse(records, clientState)
	responseBytes, err := marshalResponse(r.URL.Path, response, records, clientState)
	if err != nil {
		log.Printf("同期応答 XML 生成エラーや (ユーザー %s): %v", username, err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	s.logXML("response", responseBytes)

	writer, closeWriter, err := encodeResponseWriter(w, r)
	if err != nil {
		log.Printf("同期応答の圧縮準備エラーや (ユーザー %s): %v", username, err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	defer closeWriter()

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Vary", "Accept-Encoding")
	w.WriteHeader(http.StatusOK)
	_, _ = writer.Write(responseBytes)
}

// buildResponse は素の MonaSync の sync3 レスポンス組み立てで、
// 上流とバイト単位で等価に保っとる: account_type 属性なし、
// <bd> 板 entities なし、rt/pt 出力なし、refs は保存された
// 通りの record の dir でグループ化して <dir> 要素の中に
// 入れる。フォークの sync3 追加分は 2026-12-04 に巻き戻した
// (Phase 0-C で ChMate は entities 形式をまったく取り込めん
// ことが分かったから、このパスで直すもんは残っとらんかった
// んや; 本番は legacy レスポンスを使うで)
func buildResponse(records []store.ThreadRecord, state store.ClientState) syncxml.Response {
	type groupedThread struct {
		id     string
		record store.ThreadRecord
	}

	groups := map[string][]groupedThread{}
	entities := make([]syncxml.ResponseThread, 0, len(records))
	for index, record := range records {
		id := fmt.Sprintf("%d", index)
		groups[record.Dir] = append(groups[record.Dir], groupedThread{id: id, record: record})
		thread := syncxml.ResponseThread{
			ID:    id,
			URL:   record.URL,
			State: record.State,
		}
		if record.State == "a" || record.State == "u" {
			thread.Title = record.Title
			thread.Read = int64Ptr(record.Read)
			thread.Now = int64Ptr(record.Now)
			thread.Count = int64Ptr(record.Count)
		}
		entities = append(entities, thread)
	}

	dirNames := make([]string, 0, len(groups))
	for dirName := range groups {
		dirNames = append(dirNames, dirName)
	}
	sort.Strings(dirNames)

	dirs := make([]syncxml.ResponseDir, 0, len(dirNames))
	for _, dirName := range dirNames {
		threads := groups[dirName]
		sort.Slice(threads, func(i int, j int) bool {
			return strings.Compare(threads[i].record.URL, threads[j].record.URL) < 0
		})
		refs := make([]syncxml.ResponseThreadRef, 0, len(threads))
		for _, thread := range threads {
			refs = append(refs, syncxml.ResponseThreadRef{ID: thread.id})
		}
		dirs = append(dirs, syncxml.ResponseDir{Name: dirName, Threads: refs})
	}

	return syncxml.Response{
		Result:     "ok",
		ClientID:   state.ClientID,
		SyncNumber: state.SyncNumber,
		Remain:     state.Remain,
		Entities:   []syncxml.ResponseItems{{Threads: entities}},
		ThreadGroup: []syncxml.ResponseGroup{{
			Category: "favorite",
			Struct:   "default",
			Dirs:     dirs,
		}},
	}
}

func buildLegacyResponse(records []store.ThreadRecord, state store.ClientState) syncxml.LegacyResponse {
	groups := make(map[string][]store.ThreadRecord)
	for _, record := range records {
		groups[record.Dir] = append(groups[record.Dir], record)
	}

	dirNames := make([]string, 0, len(groups))
	for dirName := range groups {
		dirNames = append(dirNames, dirName)
	}
	sort.Strings(dirNames)

	dirs := make([]syncxml.LegacyResponseDir, 0, len(dirNames))
	for _, dirName := range dirNames {
		threads := groups[dirName]
		sort.Slice(threads, func(i int, j int) bool {
			return strings.Compare(threads[i].URL, threads[j].URL) < 0
		})

		items := make([]syncxml.LegacyResponseThread, 0, len(threads))
		for _, record := range threads {
			thread := syncxml.LegacyResponseThread{
				URL:   record.URL,
				State: record.State,
			}
			if record.State == "a" || record.State == "u" {
				thread.Title = record.Title
				thread.Read = int64Ptr(record.Read)
				thread.Now = int64Ptr(record.Now)
				thread.Count = int64Ptr(record.Count)
			}
			items = append(items, thread)
		}

		dirs = append(dirs, syncxml.LegacyResponseDir{
			Name:    dirName,
			Threads: items,
		})
	}

	return syncxml.LegacyResponse{
		SyncNumber: state.SyncNumber,
		ThreadGroup: []syncxml.LegacyResponseDir{{
			Category: "favorite",
			Dirs:     dirs,
		}},
	}
}

func marshalResponse(path string, response syncxml.Response, records []store.ThreadRecord, state store.ClientState) ([]byte, error) {
	if useLegacyResponse(path) {
		payload, err := xml.MarshalIndent(buildLegacyResponse(records, state), "", "  ")
		if err != nil {
			return nil, err
		}
		return append([]byte(xml.Header), rewriteEmptyElements(payload)...), nil
	}

	payload, err := xml.MarshalIndent(response, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), rewriteEmptyElements(payload)...), nil
}

func useLegacyResponse(path string) bool {
	return path == "/api/sync" || path == "/api/sync1"
}

var emptyThElementPattern = regexp.MustCompile(`<th([^>]*)></th>`)
var emptyThreadElementPattern = regexp.MustCompile(`<thread([^>]*)></thread>`)
var responseElementOrderPattern = regexp.MustCompile(`(?s)(\s*)(<thread_group\b[^>]*>.*?</thread_group>)(\s*)(<entities\b[^>]*>.*?</entities>)`)

func rewriteEmptyElements(payload []byte) []byte {
	payload = emptyThElementPattern.ReplaceAll(payload, []byte(`<th$1 />`))
	payload = emptyThreadElementPattern.ReplaceAll(payload, []byte(`<thread$1 />`))
	return responseElementOrderPattern.ReplaceAll(payload, []byte(`$1$4$3$2`))
}

func int64Ptr(value int64) *int64 {
	return &value
}

func (s *Server) logXML(direction string, payload []byte) {
	if !s.cfg.DumpXML {
		return
	}
	log.Printf("同期 %s の xml やで:\n%s", direction, string(payload))
}

func decodeRequestBody(r *http.Request) (io.Reader, func(), error) {
	encoding := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
	if encoding == "" {
		encoding = strings.ToLower(strings.TrimSpace(r.Header.Get("Encoding")))
	}
	if !strings.Contains(encoding, "gzip") {
		return r.Body, func() {
			_ = r.Body.Close()
		}, nil
	}

	gzipReader, err := gzip.NewReader(r.Body)
	if err != nil {
		return nil, nil, err
	}
	return gzipReader, func() {
		_ = gzipReader.Close()
		_ = r.Body.Close()
	}, nil
}

func encodeResponseWriter(w http.ResponseWriter, r *http.Request) (io.Writer, func(), error) {
	if !strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip") {
		return w, func() {}, nil
	}

	w.Header().Set("Content-Encoding", "gzip")
	gzipWriter := gzip.NewWriter(w)
	return gzipWriter, func() {
		_ = gzipWriter.Close()
	}, nil
}

// extractExtraGroups は favorite 以外の全 thread_group の生 XML を改行連結で返すで。
// 自己閉じタグや単一引用符属性も正確に扱うため xml.Decoder のトークン走査で切り出す。
func extractExtraGroups(body []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(body))
	var kept []string
	for {
		before := dec.InputOffset()
		tok, err := dec.Token()
		if err != nil {
			break
		}
		start, ok := tok.(xml.StartElement)
		if !ok || !strings.EqualFold(start.Name.Local, "thread_group") {
			continue
		}
		isFavorite := false
		for _, attr := range start.Attr {
			if strings.EqualFold(attr.Name.Local, "category") &&
				strings.EqualFold(strings.TrimSpace(attr.Value), "favorite") {
				isFavorite = true
				break
			}
		}
		if err := dec.Skip(); err != nil {
			break
		}
		after := dec.InputOffset()
		if isFavorite || before < 0 || after > int64(len(body)) || after <= before {
			continue
		}
		raw := body[before:after]
		if idx := bytes.IndexByte(raw, '<'); idx >= 0 {
			raw = raw[idx:]
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, "\n")
}
