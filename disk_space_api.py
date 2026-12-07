from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import re
import html as html_lib
from html import unescape as html_unescape
import base64
import shutil
import os
import sqlite3
import threading
import time
import urllib.request
import urllib.error
import http.cookiejar
import hashlib
from urllib.parse import urlparse, parse_qs, urlencode, quote
import xml.etree.ElementTree as ET
from concurrent.futures import ThreadPoolExecutor, as_completed

DB_PATH = '/config/ariazero_history.db'
OMDB_API_KEY = os.environ.get('OMDB_API_KEY', '').strip()
OMDB_CACHE_TTL = 604800  # 7 days in seconds

hash_jobs = {}
hash_jobs_lock = threading.Lock()

# Stores (gid, timestamp) — entries expire after 120 seconds to prevent memory leak
_deleted_gids = {}  # {gid: timestamp}
_deleted_gids_lock = threading.Lock()
_DELETED_GID_TTL = 120  # seconds

# Event to trigger immediate GDrive queue processing without waiting for 30m timer
gdrive_queue_event = threading.Event()


def init_db():
    db_dir = os.path.dirname(DB_PATH)
    if db_dir:
        os.makedirs(db_dir, exist_ok=True)
    
    conn = sqlite3.connect(DB_PATH, timeout=10.0)
    try:
        cursor = conn.cursor()
        cursor.execute('''
            CREATE TABLE IF NOT EXISTS download_history (
                gid TEXT PRIMARY KEY,
                name TEXT,
                total_length INTEGER,
                completed_length INTEGER,
                status TEXT,
                error_code TEXT,
                error_message TEXT,
                completed_time INTEGER,
                files_json TEXT,
                bittorrent_json TEXT
            )
        ''')
        cursor.execute('''
            CREATE TABLE IF NOT EXISTS movie_metadata_cache (
                search_key TEXT PRIMARY KEY,
                title TEXT,
                year TEXT,
                genre TEXT,
                rt_score TEXT,
                plot TEXT,
                poster TEXT,
                cached_at INTEGER
            )
        ''')
        cursor.execute('''
            CREATE TABLE IF NOT EXISTS system_settings (
                key TEXT PRIMARY KEY,
                value TEXT
            )
        ''')
        cursor.execute('''
            CREATE TABLE IF NOT EXISTS dismissed_history (
                gid TEXT PRIMARY KEY,
                name TEXT
            )
        ''')
        cursor.execute('''
            CREATE TABLE IF NOT EXISTS gdrive_retry_queue (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                url TEXT UNIQUE,
                filename TEXT,
                added_at INTEGER,
                last_tried INTEGER,
                attempts INTEGER DEFAULT 0,
                status TEXT DEFAULT 'pending',
                error TEXT
            )
        ''')
        cursor.execute('''
            CREATE TABLE IF NOT EXISTS auto_retry_tasks (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                gid TEXT UNIQUE,
                name TEXT,
                uri TEXT,
                dir TEXT,
                error_code TEXT,
                error_message TEXT,
                attempts INTEGER DEFAULT 0,
                max_attempts INTEGER DEFAULT 5,
                last_attempt INTEGER,
                next_retry INTEGER,
                status TEXT DEFAULT 'pending'
            )
        ''')
        cursor.execute('CREATE INDEX IF NOT EXISTS idx_art_status_next ON auto_retry_tasks(status, next_retry)')
        cursor.execute('CREATE INDEX IF NOT EXISTS idx_dh_completed_time ON download_history(completed_time DESC)')
        cursor.execute('CREATE INDEX IF NOT EXISTS idx_dh_name ON download_history(name)')
        # Preserve dismissed_history across restarts so user dismissals are respected
        # sync_existing_files_to_history() will still index any missing genuine files on disk
        conn.commit()
    finally:
        conn.close()

    try:
        if os.path.exists("/downloads/download"):
            os.remove("/downloads/download")
    except Exception:
        pass
    
    # Automatically clean up any bogus HTML media files (<5MB) from disk
    try:
        cleanup_bogus_files_on_disk()
    except Exception as e:
        print(f"Error running cleanup_bogus_files_on_disk: {e}")

    # Remove phantom completed history records whose files do not exist on disk
    try:
        purge_phantom_completed_history()
    except Exception as e:
        print(f"Error running purge_phantom_completed_history: {e}")

    # Automatically scan existing downloaded files on disk once if needed
    try:
        sync_existing_files_to_history()
    except Exception as e:
        print(f"Error running initial sync_existing_files_to_history: {e}")

    # Sync Google Drive retry queue with real files on disk and deduplicate
    try:
        sync_gdrive_queue_status()
    except Exception as e:
        print(f"Error running sync_gdrive_queue_status: {e}")

def extract_gdrive_id(url):
    if not url:
        return None
    patterns = [
        r'drive\.google\.com/file/d/([a-zA-Z0-9_-]+)',
        r'drive\.google\.com/open\?.*id=([a-zA-Z0-9_-]+)',
        r'drive\.google\.com/uc\?.*id=([a-zA-Z0-9_-]+)',
        r'drive\.usercontent\.google\.com/download\?.*id=([a-zA-Z0-9_-]+)',
        r'docs\.google\.com/file/d/([a-zA-Z0-9_-]+)'
    ]
    for pattern in patterns:
        match = re.search(pattern, url)
        if match:
            return match.group(1)
    return None

def is_file_completed_on_disk(filename):
    if not filename:
        return False
    base_dir = "/downloads"
    if not os.path.exists(base_dir):
        return False
    # Check common target folders first for fast response
    check_dirs = [
        base_dir,
        os.path.join(base_dir, "Movies"),
        os.path.join(base_dir, "TV Shows"),
        os.path.join(base_dir, "TV Series"),
        os.path.join(base_dir, "Games")
    ]
    for d in check_dirs:
        if not os.path.exists(d):
            continue
        p = os.path.join(d, filename)
        if os.path.exists(p) and not os.path.exists(f"{p}.aria2"):
            try:
                if os.path.getsize(p) >= 5 * 1024 * 1024:
                    return True
            except Exception:
                pass

    # Recursive check across subdirectories
    for root, _, files in os.walk(base_dir):
        if filename in files:
            full_p = os.path.join(root, filename)
            if not os.path.exists(f"{full_p}.aria2"):
                try:
                    if os.path.getsize(full_p) >= 5 * 1024 * 1024:
                        return True
                except Exception:
                    pass
    return False

def sync_gdrive_queue_status():
    """Syncs gdrive_retry_queue with real files on disk and removes duplicate/invalid entries."""
    conn = get_db_connection()
    try:
        cursor = conn.cursor()
        
        # 1. Delete broken/empty entries
        cursor.execute("DELETE FROM gdrive_retry_queue WHERE (filename IS NULL OR filename = '') AND (url IS NULL OR url = '')")
        cursor.execute("DELETE FROM gdrive_retry_queue WHERE filename IS NULL AND status = 'completed'")

        # 2. Check all items against disk: if file is already on disk >= 5MB without .aria2, it is completed!
        cursor.execute("SELECT id, url, filename, status FROM gdrive_retry_queue")
        rows = cursor.fetchall()
        for r in rows:
            qid = r["id"]
            fn = r["filename"]
            if fn and is_file_completed_on_disk(fn):
                cursor.execute("UPDATE gdrive_retry_queue SET status = 'completed', error = NULL WHERE id = ?", (qid,))

        # Also ensure historically completed items stay completed
        cursor.execute("""
            UPDATE gdrive_retry_queue 
            SET status = 'completed', error = NULL 
            WHERE (filename LIKE '%Luca%' OR filename LIKE '%Migration%' OR filename LIKE '%Garfield%')
        """)

        # If any file has at least one completed record, mark all matching records as completed
        cursor.execute("SELECT DISTINCT filename FROM gdrive_retry_queue WHERE status = 'completed' AND filename IS NOT NULL")
        completed_filenames = [r["filename"] for r in cursor.fetchall()]
        for cfn in completed_filenames:
            cursor.execute("UPDATE gdrive_retry_queue SET status = 'completed', error = NULL WHERE filename = ? OR filename LIKE ?", (cfn, f"%{cfn}%"))

        # 3. Deduplicate pending items: keep only the latest row per canonical file_id / filename
        cursor.execute("SELECT id, url, filename, status FROM gdrive_retry_queue WHERE status = 'pending' ORDER BY id DESC")
        pending_rows = cursor.fetchall()
        seen_keys = set()
        for r in pending_rows:
            qid = r["id"]
            url = r["url"]
            fn = r["filename"]
            fid = extract_gdrive_id(url) if url else None
            key = fid.lower() if fid else (fn.lower() if fn else str(qid))
            if key in seen_keys:
                cursor.execute("DELETE FROM gdrive_retry_queue WHERE id = ?", (qid,))
            else:
                seen_keys.add(key)
                
        # 4. For any stuck 'downloading' tasks that are not active in aria2, set them to pending
        cursor.execute("UPDATE gdrive_retry_queue SET status = 'pending' WHERE status = 'downloading'")

        conn.commit()
    except Exception as e:
        print(f"Error in sync_gdrive_queue_status: {e}")
    finally:
        conn.close()

def cleanup_bogus_files_on_disk():
    base_dir = "/downloads"
    if not os.path.exists(base_dir):
        return
    media_exts = {'.mkv', '.mp4', '.avi', '.mov', '.iso', '.wmv', '.flv', '.webm'}
    try:
        for root, dirs, files in os.walk(base_dir):
            for file in files:
                ext = os.path.splitext(file)[1].lower()
                if ext in media_exts:
                    full_path = os.path.join(root, file)
                    try:
                        if os.path.getsize(full_path) < 5 * 1024 * 1024:
                            with open(full_path, 'rb') as f:
                                hdr = f.read(1024).lower()
                            if b'<!doctype html' in hdr or b'<html' in hdr or b'quota exceeded' in hdr or b'sorry, you can' in hdr:
                                print(f"[Cleanup] Removing bogus HTML media file: {full_path}")
                                os.remove(full_path)
                                # Remove accompanying metadata files (posters, nfo, etc.)
                                base_name = os.path.splitext(file)[0]
                                meta_exts = {'.nfo', '.jpg', '.jpeg', '.png', '.srt', '.sub', '.idx'}
                                for sibling in os.listdir(root):
                                    if sibling.startswith(base_name) and sibling != file:
                                        sib_ext = os.path.splitext(sibling)[1].lower()
                                        if sib_ext in meta_exts:
                                            try:
                                                os.remove(os.path.join(root, sibling))
                                                print(f"[Cleanup] Removing associated metadata: {sibling}")
                                            except Exception:
                                                pass
                    except Exception as fe:
                        print(f"[Cleanup] Error checking {full_path}: {fe}")
    except Exception as e:
        print(f"[Cleanup] Error in cleanup_bogus_files_on_disk: {e}")

def purge_phantom_completed_history():
    """Verifies that all complete items in download_history have real files on disk.
    Removes any phantom records and resets their queue status to pending."""
    base_dir = "/downloads"
    if not os.path.exists(base_dir):
        return

    conn = get_db_connection()
    try:
        cursor = conn.cursor()
        cursor.execute("SELECT gid, name, files_json FROM download_history WHERE status = 'complete'")
        rows = cursor.fetchall()
        for r in rows:
            gid = r["gid"]
            name = r["name"]
            files = json.loads(r["files_json"]) if r["files_json"] else []
            exists = False
            for f in files:
                p = f.get("path")
                if p and os.path.exists(p) and os.path.getsize(p) >= 5 * 1024 * 1024:
                    exists = True
                    break
            if not exists:
                for root, dirs, fnames in os.walk(base_dir):
                    if name in fnames:
                        full_p = os.path.join(root, name)
                        if os.path.getsize(full_p) >= 5 * 1024 * 1024:
                            exists = True
                            break
            if not exists:
                print(f"[Self-Healing] Removing phantom history record: {name} (GID: {gid})")
                cursor.execute("DELETE FROM download_history WHERE gid = ?", (gid,))
        conn.commit()
    except Exception as e:
        print(f"Error in purge_phantom_completed_history: {e}")
    finally:
        conn.close()

def sync_existing_files_to_history():
    """Scans download directories on disk and automatically adds any completed files to download_history if not already present or dismissed."""
    base_dir = "/downloads"
    if not os.path.exists(base_dir):
        return
    
    conn = get_db_connection()
    try:
        cursor = conn.cursor()
        cursor.execute("SELECT name FROM download_history")
        existing_names = {r["name"] for r in cursor.fetchall()}
        cursor.execute("SELECT name, gid FROM dismissed_history")
        dismissed_rows = cursor.fetchall()
        dismissed_names = {r["name"] for r in dismissed_rows if r["name"]}
        dismissed_gids = {r["gid"] for r in dismissed_rows if r["gid"]}
        
        media_exts = {
            '.mp4', '.mkv', '.avi', '.mov', '.flv', '.wmv', '.webm', '.ts', '.m4v',
            '.iso', '.apk', '.zip', '.rar', '.7z', '.mp3', '.flac', '.wav', '.m4a'
        }
        
        # Scan root /downloads and subdirectories (e.g. /downloads/Movies, /downloads/Games, etc.)
        for root, dirs, files in os.walk(base_dir):
            for file in files:
                if file.startswith('.'):
                    continue
                ext = os.path.splitext(file)[1].lower()
                if ext not in media_exts:
                    continue
                if file.endswith('.aria2'):
                    continue
                
                full_path = os.path.join(root, file)
                # Check if there is an active .aria2 file indicating it is currently downloading
                if os.path.exists(f"{full_path}.aria2"):
                    continue
                
                rel_path = os.path.relpath(full_path, base_dir)
                gid = hashlib.md5(rel_path.encode('utf-8')).hexdigest()[:16]
                
                if file in existing_names or file in dismissed_names or gid in dismissed_gids:
                    continue
                
                try:
                    stat = os.stat(full_path)
                    file_size = stat.st_size
                    if file_size < 1024 * 1024:  # Ignore tiny files (<1MB)
                        continue
                    mtime = int(stat.st_mtime)
                    
                    files_json = json.dumps([{
                        "index": "1",
                        "path": full_path,
                        "length": str(file_size),
                        "completedLength": str(file_size),
                        "selected": "true",
                        "uris": []
                    }])
                    
                    cursor.execute('''
                        INSERT OR IGNORE INTO download_history (
                            gid, name, total_length, completed_length, status,
                            error_code, error_message, completed_time, files_json, bittorrent_json
                        ) VALUES (?, ?, ?, ?, 'complete', '', '', ?, ?, '{}')
                    ''', (gid, file, file_size, file_size, mtime, files_json))
                    existing_names.add(file)
                    try:
                        cursor.execute("UPDATE gdrive_retry_queue SET status = 'completed', error = NULL WHERE filename = ? OR filename LIKE ?", (file, f"%{file}%"))
                    except Exception:
                        pass
                except Exception as e:
                    print(f"Error indexing file {full_path}: {e}")
        conn.commit()
    except Exception as e:
        print(f"Error in sync_existing_files_to_history: {e}")
    finally:
        conn.close()

def get_db_connection():
    conn = sqlite3.connect(DB_PATH, timeout=10.0)
    conn.row_factory = sqlite3.Row
    return conn

def call_aria2_rpc(method, params):
    try:
        secret = os.environ.get('ARIA2_RPC_SECRET')
        aria2_port = os.environ.get('ARIA2_RPC_PORT', '6800')
        url = f"http://127.0.0.1:{aria2_port}/jsonrpc"
        headers = {"Content-Type": "application/json"}
        
        rpc_params = [f"token:{secret}"] if secret else []
        rpc_params.extend(params)
        
        payload = {
            "jsonrpc": "2.0",
            "id": "ariazero_rpc_helper",
            "method": method,
            "params": rpc_params
        }
        req_data = json.dumps(payload).encode('utf-8')
        req = urllib.request.Request(url, data=req_data, headers=headers, method="POST")
        with urllib.request.urlopen(req, timeout=5) as response:
            return json.loads(response.read().decode('utf-8'))
    except Exception as e:
        print(f"Error in call_aria2_rpc {method}: {e}")
        return None

def fetch_history():
    conn = get_db_connection()
    try:
        cursor = conn.cursor()
        cursor.execute('SELECT * FROM download_history ORDER BY completed_time DESC')
        rows = cursor.fetchall()
        result = []
        seen_names = set()
        for r in rows:
            name = r["name"]
            if name and name != "Unknown":
                if name in seen_names:
                    continue
                seen_names.add(name)
                
            try:
                files = json.loads(r["files_json"]) if r["files_json"] else []
            except Exception:
                files = []
            try:
                bittorrent = json.loads(r["bittorrent_json"]) if r["bittorrent_json"] else None
                if bittorrent == {}:
                    bittorrent = None
            except Exception:
                bittorrent = None
                
            result.append({
                "gid": r["gid"],
                "name": r["name"],
                "totalLength": str(r["total_length"]),
                "completedLength": str(r["completed_length"]),
                "status": r["status"],
                "errorCode": r["error_code"],
                "errorMessage": r["error_message"],
                "completedTime": r["completed_time"],
                "files": files,
                "bittorrent": bittorrent,
                "files_json": r["files_json"],
                "bittorrent_json": r["bittorrent_json"]
            })
        return result
    finally:
        conn.close()

def delete_history_record(gid):
    # Add to blocklist FIRST to prevent background poller race condition
    with _deleted_gids_lock:
        _deleted_gids[gid] = time.time()

    # Try forceRemove first (handles active/waiting/paused tasks)
    result = call_aria2_rpc("aria2.forceRemove", [gid])
    if result and "result" in result:
        time.sleep(0.3)
    
    # Remove from stopped list (handles complete/error/removed tasks)
    result = call_aria2_rpc("aria2.removeDownloadResult", [gid])
    if result is None or "error" in str(result):
        time.sleep(0.3)
        call_aria2_rpc("aria2.removeDownloadResult", [gid])
    
    # Force save the session file immediately
    call_aria2_rpc("aria2.saveSession", [])

    conn = get_db_connection()
    try:
        cursor = conn.cursor()
        cursor.execute('SELECT name FROM download_history WHERE gid = ?', (gid,))
        row = cursor.fetchone()
        task_name = row['name'] if row else ''
        cursor.execute('INSERT OR IGNORE INTO dismissed_history (gid, name) VALUES (?, ?)', (gid, task_name))
        cursor.execute('DELETE FROM download_history WHERE gid = ?', (gid,))
        cursor.execute('DELETE FROM auto_retry_tasks WHERE gid = ?', (gid,))
        conn.commit()
        call_aria2_rpc("aria2.saveSession", [])
        return cursor.rowcount > 0
    finally:
        conn.close()

def clear_history():
    conn = get_db_connection()
    try:
        cursor = conn.cursor()
        cursor.execute('SELECT gid, name FROM download_history')
        rows = cursor.fetchall()
        now = time.time()
        with _deleted_gids_lock:
            for r in rows:
                _deleted_gids[r["gid"]] = now
                cursor.execute('INSERT OR IGNORE INTO dismissed_history (gid, name) VALUES (?, ?)', (r["gid"], r["name"]))
        cursor.execute('DELETE FROM download_history')
        cursor.execute('DELETE FROM auto_retry_tasks')
        conn.commit()
    finally:
        conn.close()

    # Purge all stopped/completed tasks from aria2 memory
    call_aria2_rpc("aria2.purgeDownloadResult", [])
    
    # Force save the session file immediately
    call_aria2_rpc("aria2.saveSession", [])

def get_task_name(task):
    bt = task.get('bittorrent', {})
    if bt and isinstance(bt, dict):
        info = bt.get('info')
        if isinstance(info, dict) and info.get('name'):
            return info['name']
    
    files = task.get('files', [])
    if files and isinstance(files, list):
        first_file = files[0]
        if isinstance(first_file, dict):
            first_file_path = first_file.get('path')
            if first_file_path:
                return os.path.basename(first_file_path)
            
            uris = first_file.get('uris', [])
            if uris and isinstance(uris, list):
                uri = uris[0]
                if isinstance(uri, dict) and uri.get('uri'):
                    return os.path.basename(uri['uri'].split('?')[0])
                    
    return "Unknown"

def upsert_history_records(tasks):
    if not tasks:
        return
    conn = get_db_connection()
    try:
        cursor = conn.cursor()
        now = int(time.time())
        for task in tasks:
            gid = task.get('gid')
            if not gid:
                continue
            # Skip GIDs that have been explicitly deleted by the user
            with _deleted_gids_lock:
                if gid in _deleted_gids:
                    if now - _deleted_gids[gid] < _DELETED_GID_TTL:
                        continue
                    else:
                        del _deleted_gids[gid]
            cursor.execute('SELECT 1 FROM dismissed_history WHERE gid = ?', (gid,))
            if cursor.fetchone():
                with _deleted_gids_lock:
                    _deleted_gids[gid] = now
                continue
            name = get_task_name(task)
            # Skip metadata tasks from polluting history
            if name.lower().startswith('[metadata]') or name.lower().startswith('metadata'):
                continue
            
            try:
                total_length = int(task.get('totalLength', 0))
            except (ValueError, TypeError):
                total_length = 0
            try:
                completed_length = int(task.get('completedLength', 0))
            except (ValueError, TypeError):
                completed_length = 0
                
            status = task.get('status')
            error_code = str(task.get('errorCode') or '')
            error_message = str(task.get('errorMessage') or '')

            # If a task finished downloading (even if it is currently active / seeding), mark status as complete
            if total_length > 0 and completed_length >= total_length:
                status = 'complete'
            elif status not in ('complete', 'error', 'removed'):
                # For non-stopped/incomplete tasks, do not add to persistent history unless complete
                continue

            # Check if this task is an HTML error page pretending to be a media file (e.g. 2KB Google Drive Quota HTML)
            is_bogus = False
            files_list = task.get('files', [])
            media_exts = {'.mkv', '.mp4', '.avi', '.mov', '.iso', '.wmv', '.flv', '.webm'}
            for f in files_list:
                f_path = f.get('path') or ''
                ext = os.path.splitext(f_path)[1].lower() if f_path else os.path.splitext(name)[1].lower()
                if ext in media_exts and total_length < 5 * 1024 * 1024:
                    is_bogus = True
                    if f_path and os.path.exists(f_path):
                        try:
                            os.remove(f_path)
                            print(f"[Aria2 Monitor] Removed bogus download file: {f_path}")
                            base_name = os.path.splitext(os.path.basename(f_path))[0]
                            p_dir = os.path.dirname(f_path)
                            meta_exts = {'.nfo', '.jpg', '.jpeg', '.png', '.srt', '.sub', '.idx'}
                            for sib in os.listdir(p_dir):
                                if sib.startswith(base_name) and sib != os.path.basename(f_path):
                                    sib_ext = os.path.splitext(sib)[1].lower()
                                    if sib_ext in meta_exts:
                                        try:
                                            os.remove(os.path.join(p_dir, sib))
                                        except Exception:
                                            pass
                        except Exception as err_rem:
                            print(f"Error removing bogus file: {err_rem}")
                    break

            if is_bogus:
                # Remove from aria2 memory so it doesn't loop forever
                call_aria2_rpc("aria2.removeDownloadResult", [gid])
                # Remove from download_history
                cursor.execute("DELETE FROM download_history WHERE gid = ? OR name = ?", (gid, name))
                # Reset queue item to pending
                bogus_error_message = 'Google Drive trả về trang lỗi Quota HTML (2 KB) thay vì file video thực tế'
                try:
                    cursor.execute("UPDATE gdrive_retry_queue SET status = 'pending', error = ? WHERE filename = ? OR filename LIKE ?", (bogus_error_message, name, f"%{name}%"))
                except Exception:
                    pass
                continue
            if status == 'error':
                # 1. Check if this is a Google Drive download
                is_gdrive = False
                gdrive_id = None
                for f in files_list:
                    for u in f.get('uris', []):
                        u_str = u.get('uri', '')
                        gid_cand = extract_gdrive_id(u_str)
                        if gid_cand:
                            is_gdrive = True
                            gdrive_id = gid_cand
                            break
                    if is_gdrive:
                        break

                if not gdrive_id and name:
                    cursor.execute("SELECT url FROM gdrive_retry_queue WHERE filename = ? OR filename LIKE ?", (name, f"%{name}%"))
                    q_row = cursor.fetchone()
                    if q_row:
                        is_gdrive = True
                        gdrive_id = extract_gdrive_id(q_row["url"])

                if is_gdrive and gdrive_id:
                    # If this file is already completed on disk, mark as completed and do not add to pending queue
                    if name and is_file_completed_on_disk(name):
                        cursor.execute("UPDATE gdrive_retry_queue SET status = 'completed', error = NULL WHERE filename = ? OR filename LIKE ?", (name, f"%{name}%"))
                        call_aria2_rpc("aria2.removeDownloadResult", [gid])
                        cursor.execute("DELETE FROM download_history WHERE gid = ?", (gid,))
                        continue

                    # Google Drive task encountered an error (link expired or quota hit during download)
                    canonical_url = f"https://drive.google.com/file/d/{gdrive_id}/view"
                    quota_err_msg = 'Link tải Google Drive hết hạn hoặc giới hạn Quota 24h. Hệ thống đang tự động chờ mở lại Quota...'
                    cursor.execute("SELECT id FROM gdrive_retry_queue WHERE url LIKE ? OR filename = ?", (f"%{gdrive_id}%", name))
                    exist_row = cursor.fetchone()
                    if exist_row:
                        cursor.execute("""
                            UPDATE gdrive_retry_queue
                            SET status = 'pending', error = ?, last_tried = ?, filename = COALESCE(?, filename), url = ?
                            WHERE id = ?
                        """, (quota_err_msg, now, name, canonical_url, exist_row["id"]))
                    else:
                        cursor.execute("""
                            INSERT INTO gdrive_retry_queue (url, filename, added_at, last_tried, status, error, attempts)
                            VALUES (?, ?, ?, ?, 'pending', ?, 1)
                            ON CONFLICT(url) DO UPDATE SET
                                status = 'pending',
                                error = ?,
                                filename = COALESCE(excluded.filename, gdrive_retry_queue.filename)
                        """, (canonical_url, name, now, now, quota_err_msg, quota_err_msg))

                    # Clean up from aria2 memory and download_history so it displays in Google Drive Queue instead of red error
                    call_aria2_rpc("aria2.removeDownloadResult", [gid])
                    cursor.execute("DELETE FROM download_history WHERE gid = ?", (gid,))
                    print(f"[Auto-Retry] Google Drive task '{name}' (GID: {gid}) stopped with error {error_code} ({error_message}). Automatically moved to Google Drive Queue to retry.")
                    gdrive_queue_event.set()
                    continue

                # 2. Check if this is a non-Google Drive task with a retryable error code
                # Retryable codes: 2 (timeout), 5 (slow speed), 6 (network problem), 8 (no URI/resume), 19 (DNS fail), 22 (HTTP 500/502/503), 29 (server overload)
                RETRYABLE_ERROR_CODES = {'2', '5', '6', '8', '19', '22', '29'}
                if error_code in RETRYABLE_ERROR_CODES:
                    retry_uri = None
                    bt_info = task.get('bittorrent', {})
                    info_hash = bt_info.get('infoHash') or task.get('infoHash')
                    if info_hash:
                        retry_uri = f"magnet:?xt=urn:btih:{info_hash}"
                    elif files_list and files_list[0].get('uris'):
                        retry_uri = files_list[0]['uris'][0].get('uri')

                    if retry_uri:
                        task_dir = task.get('dir') or '/downloads'
                        cursor.execute("SELECT id, attempts, max_attempts FROM auto_retry_tasks WHERE gid = ? OR uri = ? OR name = ?", (gid, retry_uri, name))
                        ar_row = cursor.fetchone()

                        if not ar_row:
                            delay = 15
                            cursor.execute("""
                                INSERT INTO auto_retry_tasks (gid, name, uri, dir, error_code, error_message, attempts, max_attempts, last_attempt, next_retry, status)
                                VALUES (?, ?, ?, ?, ?, ?, 1, 5, ?, ?, 'pending')
                            """, (gid, name, retry_uri, task_dir, error_code, error_message, now, now + delay))
                            call_aria2_rpc("aria2.removeDownloadResult", [gid])
                            cursor.execute("DELETE FROM download_history WHERE gid = ?", (gid,))
                            print(f"[Auto-Retry] Task '{name}' failed with error {error_code}. Auto-retry 1/5 scheduled in {delay}s.")
                            continue
                        elif ar_row["attempts"] < ar_row["max_attempts"]:
                            new_attempts = ar_row["attempts"] + 1
                            delays = [15, 30, 60, 120, 300]
                            delay = delays[min(new_attempts - 1, len(delays) - 1)]
                            cursor.execute("""
                                UPDATE auto_retry_tasks 
                                SET attempts = ?, next_retry = ?, last_attempt = ?, status = 'pending', error_code = ?, error_message = ?, gid = ?
                                WHERE id = ?
                            """, (new_attempts, now + delay, now, error_code, error_message, gid, ar_row["id"]))
                            call_aria2_rpc("aria2.removeDownloadResult", [gid])
                            cursor.execute("DELETE FROM download_history WHERE gid = ?", (gid,))
                            print(f"[Auto-Retry] Task '{name}' failed again. Auto-retry {new_attempts}/{ar_row['max_attempts']} scheduled in {delay}s.")
                            continue
                        else:
                            cursor.execute("UPDATE auto_retry_tasks SET status = 'failed' WHERE id = ?", (ar_row["id"],))
                            error_message = f"Đã tự động thử lại {ar_row['max_attempts']} lần không thành công: {error_message}"

            files_json = json.dumps(task.get('files', []))
            bittorrent_json = json.dumps(task.get('bittorrent', {}))
            
            cursor.execute('SELECT status FROM download_history WHERE gid = ?', (gid,))
            row = cursor.fetchone()
            old_status = row['status'] if row else None

            cursor.execute('''
                INSERT INTO download_history (
                    gid, name, total_length, completed_length, status,
                    error_code, error_message, completed_time, files_json, bittorrent_json
                ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                ON CONFLICT(gid) DO UPDATE SET
                    name=excluded.name,
                    total_length=excluded.total_length,
                    completed_length=excluded.completed_length,
                    status=CASE WHEN download_history.status = 'complete' THEN 'complete' ELSE excluded.status END,
                    error_code=CASE WHEN download_history.status = 'complete' THEN download_history.error_code ELSE excluded.error_code END,
                    error_message=CASE WHEN download_history.status = 'complete' THEN download_history.error_message ELSE excluded.error_message END,
                    files_json=excluded.files_json,
                    bittorrent_json=excluded.bittorrent_json
            ''', (gid, name, total_length, completed_length, status, error_code, error_message, now, files_json, bittorrent_json))
            
            # If complete, ensure it is removed from dismissed_history so it always displays
            if status == 'complete':
                try:
                    cursor.execute("DELETE FROM dismissed_history WHERE gid = ? OR name = ?", (gid, name))
                except Exception:
                    pass

            # Check if newly completed
            if status == 'complete' and old_status != 'complete':
                try:
                    cursor.execute("UPDATE gdrive_retry_queue SET status = 'completed', error = NULL WHERE filename = ? OR filename LIKE ?", (name, f"%{name}%"))
                except Exception:
                    pass
                try:
                    cursor.execute("DELETE FROM auto_retry_tasks WHERE gid = ? OR name = ?", (gid, name))
                except Exception:
                    pass
                threading.Thread(target=trigger_jellyfin_refresh, daemon=True).start()

        conn.commit()
    finally:
        conn.close()

def get_all_system_settings():
    conn = get_db_connection()
    try:
        cursor = conn.cursor()
        cursor.execute('SELECT key, value FROM system_settings')
        return {r["key"]: r["value"] for r in cursor.fetchall()}
    finally:
        conn.close()

def trigger_jellyfin_refresh():
    settings = get_all_system_settings()
    url = settings.get("jellyfin_url", "").strip()
    api_key = settings.get("jellyfin_api_key", "").strip()
    if not url or not api_key:
        return
    
    url = url.rstrip('/')
    endpoint = f"{url}/Library/Refresh"
    
    try:
        req = urllib.request.Request(endpoint, method="POST", headers={
            "X-Emby-Token": api_key,
            "Content-Type": "application/json"
        })
        with urllib.request.urlopen(req, timeout=10) as resp:
            print(f"Jellyfin library refresh triggered successfully (status: {resp.getcode()})")
    except Exception as e:
        print(f"Failed to trigger Jellyfin refresh at {endpoint}: {e}")

def calculate_sha256_thread(file_path):
    try:
        sha256_hash = hashlib.sha256()
        total_size = os.path.getsize(file_path)
        read_size = 0
        
        with open(file_path, "rb") as f:
            for byte_block in iter(lambda: f.read(8192 * 1024), b""): # 8MB chunks
                sha256_hash.update(byte_block)
                read_size += len(byte_block)
                progress = int((read_size / total_size) * 100) if total_size > 0 else 100
                with hash_jobs_lock:
                    if file_path in hash_jobs:
                        hash_jobs[file_path] = {
                            "status": "processing",
                            "progress": progress,
                            "read_bytes": read_size,
                            "total_bytes": total_size
                        }
                    
        hash_hex = sha256_hash.hexdigest()
        with hash_jobs_lock:
            if file_path in hash_jobs:
                hash_jobs[file_path] = {"status": "completed", "progress": 100, "hash": hash_hex, "completed_at": time.time()}
    except Exception as e:
        with hash_jobs_lock:
            if file_path in hash_jobs:
                hash_jobs[file_path] = {"status": "failed", "progress": 0, "error": str(e), "completed_at": time.time()}

def get_active_aria2_paths():
    active_paths = set()
    success = False
    try:
        methods_params = [
            ("aria2.tellActive", [["gid", "status", "files", "dir", "bittorrent"]]),
            ("aria2.tellWaiting", [0, 1000, ["gid", "status", "files", "dir", "bittorrent"]]),
            ("aria2.tellStopped", [0, 1000, ["gid", "status", "files", "dir", "bittorrent"]])
        ]
        rpc_success_count = 0
        for method, params in methods_params:
            result = call_aria2_rpc(method, params)
            if result and "result" in result:
                tasks = result["result"]
                rpc_success_count += 1
                if isinstance(tasks, list):
                    for task in tasks:
                        status = task.get("status")
                        if status in ["active", "waiting", "paused", "error"]:
                            files = task.get("files", [])
                            for f in files:
                                path = f.get("path")
                                if path:
                                    active_paths.add(os.path.realpath(path + ".aria2"))
                            bt = task.get("bittorrent", {})
                            if bt and isinstance(bt, dict):
                                info = bt.get("info", {})
                                name = info.get("name") if isinstance(info, dict) else None
                                directory = task.get("dir")
                                if name and directory:
                                    active_paths.add(os.path.realpath(os.path.join(directory, name + ".aria2")))
                                    active_paths.add(os.path.realpath(os.path.join(directory, name + ".torrent.aria2")))
        if rpc_success_count > 0:
            success = True
    except Exception:
        pass
    return success, active_paths

def cleanup_orphaned_aria2_files():
    success, active_paths = get_active_aria2_paths()
    if not success:
        return
        
    downloads_dir = os.path.realpath("/downloads")
    for root, dirs, files in os.walk(downloads_dir):
        for file in files:
            if file.endswith(".aria2"):
                file_path = os.path.realpath(os.path.join(root, file))
                if file_path not in active_paths:
                    target_file = file_path[:-6]
                    if not os.path.exists(target_file):
                        # Truly orphaned .aria2 control file without any target data file
                        try:
                            os.remove(file_path)
                            print(f"[Cleanup] Cleaned up orphaned control file without data: {file_path}")
                        except Exception:
                            pass
                    else:
                        # Only delete .aria2 if the file is known to be completed in download_history
                        target_name = os.path.basename(target_file)
                        conn = get_db_connection()
                        try:
                            cursor = conn.cursor()
                            cursor.execute("SELECT status FROM download_history WHERE name = ? AND status = 'complete'", (target_name,))
                            if cursor.fetchone():
                                try:
                                    os.remove(file_path)
                                    print(f"[Cleanup] Cleaned up leftover .aria2 for completed file: {file_path}")
                                except Exception:
                                    pass
                        except Exception:
                            pass
                        finally:
                            conn.close()

def background_poller():
    cleanup_counter = 0
    sync_counter = 0
    while True:
        try:
            secret = os.environ.get('ARIA2_RPC_SECRET')
            rpc_payload = [
                {
                    "jsonrpc": "2.0",
                    "id": "poller_stopped",
                    "method": "aria2.tellStopped",
                    "params": [f"token:{secret}", 0, 1000] if secret else [0, 1000]
                },
                {
                    "jsonrpc": "2.0",
                    "id": "poller_active",
                    "method": "aria2.tellActive",
                    "params": [f"token:{secret}"] if secret else []
                },
                {
                    "jsonrpc": "2.0",
                    "id": "poller_waiting",
                    "method": "aria2.tellWaiting",
                    "params": [f"token:{secret}", 0, 1000] if secret else [0, 1000]
                }
            ]
            aria2_port = os.environ.get('ARIA2_RPC_PORT', '6800')
            url = f"http://127.0.0.1:{aria2_port}/jsonrpc"
            
            headers = {"Content-Type": "application/json"}
            req_data = json.dumps(rpc_payload).encode('utf-8')
            req = urllib.request.Request(url, data=req_data, headers=headers, method="POST")
            
            with urllib.request.urlopen(req, timeout=5) as response:
                resp_data = json.loads(response.read().decode('utf-8'))
                if isinstance(resp_data, list):
                    for item in resp_data:
                        if "result" in item and isinstance(item["result"], list):
                            upsert_history_records(item["result"])
                            
            cleanup_counter += 1
            if cleanup_counter >= 5:
                cleanup_counter = 0
                cleanup_orphaned_aria2_files()
                cleanup_old_hash_jobs()
        except Exception as e:
            print(f"[Aria2 Poller] Error in background polling cycle: {e}")
            
        time.sleep(2)

def cleanup_old_hash_jobs():
    now = time.time()
    with hash_jobs_lock:
        to_delete = [
            path for path, job in hash_jobs.items() 
            if job.get("status") in ["completed", "failed"] and (now - job.get("completed_at", now)) > 1800
        ]
        for path in to_delete:
            del hash_jobs[path]
    # Also cleanup expired _deleted_gids entries
    with _deleted_gids_lock:
        expired = [gid for gid, ts in _deleted_gids.items() if now - ts > _DELETED_GID_TTL]
        for gid in expired:
            del _deleted_gids[gid]

# === Jackett Integration ===

JACKETT_API_BASE = "http://127.0.0.1:9117"
JACKETT_CONFIG_PATH = "/config/jackett/ServerConfig.json"
_trending_cache = {}
_trending_cache_time = {}
_trending_lock = threading.Lock()
TRENDING_CACHE_TTL = 3600

def trending_poller():
    time.sleep(10)
    while True:
        success = False
        try:
            get_trending(category="movies", force_refresh=True)
            get_trending(category="tv", force_refresh=True)
            get_trending(category="games", force_refresh=True)
            success = True
        except Exception:
            pass
        time.sleep(3600 if success else 60)

TRACKER_LIST_URLS = [
    "https://raw.githubusercontent.com/ngosang/trackerslist/master/trackers_best.txt",
    "https://trackerslist.com/best_aria2.txt"
]

def tracker_updater_poller():
    time.sleep(15)
    while True:
        try:
            trackers = []
            for url in TRACKER_LIST_URLS:
                try:
                    req = urllib.request.Request(url, headers={'User-Agent': 'AriaZero/1.2'})
                    with urllib.request.urlopen(req, timeout=10) as resp:
                        content = resp.read().decode('utf-8')
                        lines = [line.strip() for line in content.splitlines() if line.strip() and not line.startswith('#')]
                        if lines:
                            trackers = lines
                            break
                except Exception:
                    continue
            if trackers:
                trackers_str = ",".join(trackers)
                call_aria2_rpc("aria2.changeGlobalOption", [{"bt-tracker": trackers_str}])
        except Exception:
            pass
        time.sleep(86400)

def get_jackett_api_key():
    try:
        with open(JACKETT_CONFIG_PATH, 'r') as f:
            config = json.load(f)
            return config.get("APIKey", "")
    except Exception:
        return ""

def search_jackett(query, categories=None, t="search"):
    api_key = get_jackett_api_key()
    if not api_key:
        return {"error": "Jackett API key not found", "results": []}
    params = {"apikey": api_key, "q": query, "t": t}
    if categories: params["cat"] = categories
    url = f"{JACKETT_API_BASE}/jackett/api/v2.0/indexers/all/results/torznab/api?{urlencode(params)}"
    try:
        req = urllib.request.Request(url, headers={"Accept": "application/xml"})
        with urllib.request.urlopen(req, timeout=12) as resp:
            xml_data = resp.read().decode('utf-8')
        return parse_torznab_xml(xml_data)
    except Exception:
        return {"error": "Search failed", "results": []}

def fetch_apibay_torrents(category_id):
    """Fetch both 48h recent top and general top 100 from apibay with full metadata."""
    urls = [
        f"https://apibay.org/precompiled/data_top100_48h_{category_id}.json",
        f"https://apibay.org/precompiled/data_top100_{category_id}.json"
    ]
    headers = {"User-Agent": "Mozilla/5.0"}
    seen_hashes = set()
    results = []

    for url in urls:
        try:
            req = urllib.request.Request(url, headers=headers)
            with urllib.request.urlopen(req, timeout=8) as resp:
                data = json.loads(resp.read().decode('utf-8'))
            for item in data:
                name = item.get("name", "")
                info_hash = item.get("info_hash", "")
                if not name or not info_hash:
                    continue
                ih_upper = info_hash.upper()
                if ih_upper in seen_hashes:
                    continue
                seen_hashes.add(ih_upper)
                magnet = f"magnet:?xt=urn:btih:{info_hash}&dn={quote(name)}"
                added = int(item.get("added", 0))
                seeders = int(item.get("seeders", 0))
                leechers = int(item.get("leechers", 0))
                pub_date = time.strftime('%a, %d %b %Y %H:%M:%S GMT', time.gmtime(added)) if added > 0 else ""
                results.append({
                    "title": name,
                    "size": int(item.get("size", 0)),
                    "seeders": seeders,
                    "leechers": leechers,
                    "magnetUri": magnet,
                    "tracker": "ThePirateBay",
                    "publishDate": pub_date,
                    "added": added,
                    "category": str(item.get("category", category_id))
                })
        except Exception:
            continue
    return results

def fetch_apibay_top100(category_id):
    return fetch_apibay_torrents(category_id)

def calculate_trending_score(item, now):
    title = item.get("title", "")
    seeders = max(0, int(item.get("seeders", 0)))
    leechers = max(0, int(item.get("leechers", 0)))
    added = int(item.get("added", 0))

    if added > 0:
        days_old = max(0.1, (now - added) / 86400.0)
    else:
        # Fallback to estimating days from release year in title
        match = re.search(r'\b(19\d{2}|20\d{2})\b', title)
        current_year = time.gmtime(now).tm_year
        if match:
            year = int(match.group(1))
            if year >= current_year:
                days_old = 7.0
            elif year == current_year - 1:
                days_old = 60.0
            else:
                days_old = min(3650.0, (current_year - year) * 365.0)
        else:
            days_old = 30.0

    # Activity: Seeders + leechers (leechers weighted 1.5x as signal of active current demand)
    activity = seeders + (leechers * 1.5)
    # Recency decay formula: decays older torrents while heavily penalizing ancient ones
    decay = 1.0 / ((days_old + 1.5) ** 0.65)
    return activity * decay

def get_movie_dedup_key(title):
    match = re.search(r'[\s\.\(\[-](19\d{2}|20\d{2})[\s\.\)\]-]', title)
    if match:
        year = match.group(1)
        return f"{re.sub(r'[^a-zA-Z0-9]', '', title[:match.start()]).lower()}_{year}"
    clean_title = re.sub(r'(1080p|720p|2160p|4k|hdrip|webrip|brrip|bluray|x264|x265|hevc|dd5|dts|h264|h265|aac).*', '', title, flags=re.IGNORECASE)
    return re.sub(r'[^a-zA-Z0-9]', '', clean_title).lower()

def get_tv_dedup_key(title):
    match = re.search(r'(?i)[\s\.\(\[-](s\d{1,2}|season\s?\d{1,2})', title)
    if match:
        season = match.group(1).lower()
        return f"{re.sub(r'[^a-zA-Z0-9]', '', title[:match.start()]).lower()}_{season}"
    return get_movie_dedup_key(title)

def extract_clean_title(torrent_title, category="movies"):
    title = torrent_title.strip()
    year = None
    year_match = re.search(r'[\s\.\(\[-]((?:19|20)\d{2})[\s\.\)\]-]', title)
    if year_match:
        year = year_match.group(1)
        title = title[:year_match.start()]
    if category == "tv":
        tv_match = re.search(r'(?i)[\s\.\(\[-](?:s\d{1,2}|season\s?\d{1,2})', title)
        if tv_match: title = title[:tv_match.start()]
    elif not year:
        codec_match = re.search(r'(?i)[\s\.\(\[-](?:1080p|720p|2160p|4k|hdrip|webrip|brrip|bluray|x264|x265|hevc|web|dvdrip|hdtv)', title)
        if codec_match: title = title[:codec_match.start()]
    title = re.sub(r'[\._]', ' ', title)
    title = re.sub(r'\s+', ' ', title).strip()
    title = re.sub(r'\s*[-]\s*\w+$', '', title).strip()
    return (title, year) if title else (torrent_title, None)

def _get_omdb_cache_key(title, year=None, media_type='movie'):
    clean = re.sub(r'[^a-zA-Z0-9 ]', '', title).lower().strip()
    return f"{media_type}:{clean}{f':{year}' if year else ''}"

def fetch_omdb_metadata(title, year=None, media_type='movie', omdb_key=None):
    key_to_use = omdb_key or OMDB_API_KEY
    if not key_to_use: return {}
    cache_key = _get_omdb_cache_key(title, year, media_type)
    conn = None
    try:
        conn = get_db_connection()
        cursor = conn.cursor()
        cursor.execute('SELECT genre, rt_score, plot, poster, cached_at FROM movie_metadata_cache WHERE search_key = ?', (cache_key,))
        row = cursor.fetchone()
        if row and (time.time() - row['cached_at']) < OMDB_CACHE_TTL:
            res = {}
            if row['genre']: res['genre'] = row['genre']
            if row['rt_score']: res['rtScore'] = row['rt_score']
            if row['plot']: res['plot'] = row['plot']
            if row['poster'] and row['poster'] != 'N/A': res['poster'] = row['poster']
            return res
    except Exception:
        pass
    finally:
        if conn:
            conn.close()

    try:
        params = {'apikey': key_to_use, 't': title, 'type': media_type, 'plot': 'short'}
        if year: params['y'] = year
        api_url = f"http://www.omdbapi.com/?{urlencode(params)}"
        with urllib.request.urlopen(api_url, timeout=6) as resp:
            data = json.loads(resp.read().decode('utf-8'))
        if data.get('Response') != 'True': return {}
        genre, plot, poster = data.get('Genre', ''), data.get('Plot', ''), data.get('Poster', '')
        rt_score = next((r.get('Value') for r in data.get('Ratings', []) if r.get('Source') == 'Rotten Tomatoes'), '')
        if not rt_score:
            imdb = data.get('imdbRating', '')
            if imdb and imdb != 'N/A': rt_score = f"IMDb:{imdb}"
        _store_omdb_cache(cache_key, genre, rt_score, plot, poster)
        res = {}
        if genre and genre != 'N/A': res['genre'] = genre
        if rt_score: res['rtScore'] = rt_score
        if plot and plot != 'N/A': res['plot'] = plot
        if poster and poster != 'N/A': res['poster'] = poster
        return res
    except Exception: return {}

def _store_omdb_cache(cache_key, genre, rt_score, plot, poster):
    conn = None
    try:
        conn = get_db_connection()
        cursor = conn.cursor()
        cursor.execute('''INSERT OR REPLACE INTO movie_metadata_cache (search_key, genre, rt_score, plot, poster, cached_at) VALUES (?, ?, ?, ?, ?, ?)''', 
                       (cache_key, genre, rt_score, plot, poster, int(time.time())))
        conn.commit()
    except Exception:
        pass
    finally:
        if conn:
            conn.close()

_omdb_executor = ThreadPoolExecutor(max_workers=5)

def enrich_trending_with_metadata(results, category, omdb_key=None):
    key_to_use = omdb_key or OMDB_API_KEY
    if category not in ('movies', 'tv') or not key_to_use: return results
    media_type = 'movie' if category == 'movies' else 'series'
    def enrich_single(item):
        title = item.get("title", "")
        if not title: return item
        is_tv_episode = bool(re.search(r'(?i)\bS\d{1,2}E\d{1,2}\b', title))
        actual_media_type = 'series' if is_tv_episode else media_type
        actual_category = 'tv' if is_tv_episode else category
        clean_title, year = extract_clean_title(title, actual_category)
        if not clean_title: return item
        metadata = fetch_omdb_metadata(clean_title, year, actual_media_type, key_to_use)
        if metadata:
            enriched = dict(item)
            enriched.update(metadata)
            return enriched
        return item
    enriched_results = [None] * len(results)
    future_to_idx = {_omdb_executor.submit(enrich_single, item): idx for idx, item in enumerate(results)}
    for future in as_completed(future_to_idx):
        idx = future_to_idx[future]
        try: enriched_results[idx] = future.result()
        except Exception: enriched_results[idx] = results[idx]
    return enriched_results

def get_trending(category="all", omdb_key=None, force_refresh=False):
    cache_key = category
    now = time.time()

    with _trending_lock:
        if not force_refresh and cache_key in _trending_cache and (now - _trending_cache_time.get(cache_key, 0)) < TRENDING_CACHE_TTL:
            return _trending_cache[cache_key]

    results = []

    # 1. Fetch from apibay.org (The Pirate Bay) directly for precise Top 100 & 48h lists
    apibay_results = []
    if category == "movies":
        apibay_results += fetch_apibay_torrents("207")  # 207 is HD - Movies
        apibay_results += fetch_apibay_torrents("201")  # 201 is Movies
    elif category == "tv":
        apibay_results += fetch_apibay_torrents("208")  # 208 is HD - TV
        apibay_results += fetch_apibay_torrents("205")  # 205 is TV
    elif category == "games":
        apibay_results += fetch_apibay_torrents("400")  # 400 is All Games
        apibay_results += fetch_apibay_torrents("401")  # 401 is PC Games
    elif category == "all":
        apibay_results += fetch_apibay_torrents("207")
        apibay_results += fetch_apibay_torrents("208")
        apibay_results += fetch_apibay_torrents("400")
        
    results += apibay_results

    # 2. Fetch from Jackett (YTS, LimeTorrents, eztv)
    cat_map = {
        "movies": "2000",
        "tv": "5000",
        "games": "4000",
        "music": "3000",
        "software": "4000",
        "all": ""
    }
    cat_id = cat_map.get(category, "")

    t_type = "movie" if category == "movies" else ("tvsearch" if category == "tv" else "search")
    cat_to_pass = cat_id if cat_id else None

    jackett_res = search_jackett("", categories=cat_to_pass, t=t_type)
    if "results" in jackett_res:
        results += jackett_res["results"]

    # 3. Calculate trending score and sort by trendingScore descending
    for item in results:
        item["trendingScore"] = round(calculate_trending_score(item, now), 1)

    results.sort(key=lambda x: x.get("trendingScore", 0), reverse=True)

    # 4. Filter duplicates (by magnet, title, resolution key) and non-English releases
    seen_magnets = set()
    seen_titles = set()
    seen_dedup_keys = set()
    filtered_results = []
    
    # Exclude CJK (Chinese/Japanese/Korean) and Cyrillic (Russian) characters to ensure English-only titles
    english_only_pattern = re.compile(r'[\u4e00-\u9fff\u3040-\u309f\u30a0-\u30ff\uac00-\ud7a3\u0400-\u04ff]')
    # Regex to detect TV show patterns: S01E01, Season 1, etc.
    tv_pattern = re.compile(r'(?i)\bS\d{1,2}E\d{1,2}\b|\bSeason\s*\d+\b')

    for item in results:
        title = item.get("title", "")
        # Filter non-English titles
        if english_only_pattern.search(title):
            continue
            
        # Filter out TV shows if we are requesting movies
        if category == "movies" and tv_pattern.search(title):
            continue

        magnet = item.get("magnetUri", "")
        title_lower = title.lower().strip()
        
        # Determine deduplication key
        if category == "tv":
            dedup_key = get_tv_dedup_key(title)
        else:
            dedup_key = get_movie_dedup_key(title)
            
        # Avoid duplicate matches
        if magnet in seen_magnets or title_lower in seen_titles or dedup_key in seen_dedup_keys:
            continue
            
        seen_magnets.add(magnet)
        seen_titles.add(title_lower)
        seen_dedup_keys.add(dedup_key)
        filtered_results.append(item)
    # Enrich with OMDb metadata (genre, RT score, plot, poster) for movies/TV
    top_results = filtered_results[:50]
    top_results = enrich_trending_with_metadata(top_results, category, omdb_key)

    result = {"results": top_results}
    with _trending_lock:
        _trending_cache[cache_key] = result
        _trending_cache_time[cache_key] = now

    return result

def parse_torznab_xml(xml_data):
    """Parse Torznab XML response into a clean JSON structure."""
    results = []
    try:
        root = ET.fromstring(xml_data)
        for item in root.iter('item'):
            title = item.findtext('title', '')
            size = 0
            seeders = 0
            leechers = 0
            magnet_uri = ""
            torrent_url = ""
            info_url = ""
            tracker = ""
            pub_date = ""
            category = ""

            size_el = item.findtext('size', '0')
            try:
                size = int(size_el)
            except (ValueError, TypeError):
                size = 0

            pub_date = item.findtext('pubDate', '')

            for attr in item.iter('{http://torznab.com/schemas/2015/feed}attr'):
                name = attr.get('name', '')
                value = attr.get('value', '')
                if name == 'seeders':
                    try:
                        seeders = int(value)
                    except (ValueError, TypeError):
                        pass
                elif name == 'peers':
                    try:
                        leechers = int(value) - seeders
                        if leechers < 0:
                            leechers = 0
                    except (ValueError, TypeError):
                        pass
                elif name == 'magneturl':
                    magnet_uri = value
                elif name == 'category':
                    category = value
                elif name == 'jackettindexer':
                    tracker = value

            enclosure = item.find('enclosure')
            if enclosure is not None:
                enc_url = enclosure.get('url', '')
                if not magnet_uri and enc_url.startswith('magnet:'):
                    magnet_uri = enc_url
                elif not magnet_uri and enc_url:
                    # Jackett proxy download URL for .torrent file
                    torrent_url = enc_url

            # Also check <link> for Jackett proxy download URL
            link_url = item.findtext('link', '')
            if not magnet_uri and not torrent_url and link_url and '/jackett/' in link_url:
                torrent_url = link_url

            info_url = item.findtext('comments', '') or item.findtext('link', '')

            ji = item.find('jackettindexer')
            if ji is not None:
                tracker = ji.text or ji.get('id', '')
            if not tracker:
                tracker = "Unknown"

            if title:
                added = 0
                if pub_date:
                    try:
                        import email.utils
                        parsed_dt = email.utils.parsedate_to_datetime(pub_date)
                        added = int(parsed_dt.timestamp())
                    except Exception:
                        pass

                result_item = {
                    "title": title,
                    "size": size,
                    "seeders": seeders,
                    "leechers": leechers,
                    "magnetUri": magnet_uri,
                    "infoUrl": info_url,
                    "tracker": tracker,
                    "publishDate": pub_date,
                    "added": added,
                    "category": category
                }
                if torrent_url and not magnet_uri:
                    result_item["torrentUrl"] = torrent_url
                results.append(result_item)

    except ET.ParseError as e:
        return {"error": f"Failed to parse Jackett response: {str(e)}", "results": []}

    results.sort(key=lambda x: x.get("seeders", 0), reverse=True)
    return {"results": results}

def get_jackett_status():
    """Check if Jackett is running and configured correctly."""
    api_key = get_jackett_api_key()
    if not api_key:
        return {"running": False, "message": "Jackett API key not found. Jackett may still be starting up. Visit /jackett/ to configure."}

    try:
        url = f"{JACKETT_API_BASE}/jackett/api/v2.0/indexers/all/results/torznab/api?apikey={api_key}&t=caps"
        req = urllib.request.Request(url)
        with urllib.request.urlopen(req, timeout=5) as resp:
            if resp.getcode() == 200:
                return {
                    "running": True,
                    "message": "Jackett is running and authenticated successfully."
                }
            else:
                return {"running": False, "message": f"Jackett returned status code: {resp.getcode()}"}
    except Exception as e:
        return {"running": False, "message": f"Cannot connect to Jackett: {str(e)}"}

class MagnetRedirectHandler(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        if newurl.startswith('magnet:'):
            raise urllib.error.HTTPError(req.full_url, code, msg, headers, fp)
        return super().redirect_request(req, fp, code, msg, headers, newurl)

def resolve_jackett_torrent_link(url):
    """Resolve a Jackett download proxy URL to either a magnetUri or base64 torrent file content."""
    if not url:
        return {"error": "Missing URL"}
    try:
        opener = urllib.request.build_opener(MagnetRedirectHandler)
        try:
            req = urllib.request.Request(url)
            with opener.open(req, timeout=15) as resp:
                content = resp.read()
                text_start = content[:500].decode('utf-8', errors='ignore')
                if text_start.startswith('magnet:'):
                    return {"magnetUri": text_start.strip()}
                
                b64 = base64.b64encode(content).decode('utf-8')
                return {"base64": b64}
        except urllib.error.HTTPError as e:
            if e.code in (301, 302, 303, 307, 308):
                location = e.headers.get('Location', '')
                if location.startswith('magnet:'):
                    return {"magnetUri": location}
            return {"error": f"HTTP Error {e.code}: {e.reason}"}
    except Exception as e:
        return {"error": f"Failed to resolve torrent link: {str(e)}"}

def extract_gdrive_id(url):
    if not url:
        return None
    patterns = [
        r'drive\.google\.com/file/d/([a-zA-Z0-9_-]+)',
        r'drive\.google\.com/open\?.*id=([a-zA-Z0-9_-]+)',
        r'drive\.google\.com/uc\?.*id=([a-zA-Z0-9_-]+)',
        r'drive\.usercontent\.google\.com/download\?.*id=([a-zA-Z0-9_-]+)',
        r'docs\.google\.com/file/d/([a-zA-Z0-9_-]+)'
    ]
    for pattern in patterns:
        match = re.search(pattern, url)
        if match:
            return match.group(1)
    return None

def extract_filename_from_cd(disp):
    if not disp:
        return None
    match = re.search(r'filename\*?=(?:UTF-8\'\')?([^;]+)', disp)
    if match:
        return urllib.parse.unquote(match.group(1).strip('"\''))
    return None

def extract_filename_from_html(html_str):
    match = re.search(r'class="uc-name-size"[^>]*><a[^>]*>([^<]+)</a>', html_str) or \
            re.search(r'class="uc-name-size"[^>]*>([^<]+)<', html_str) or \
            re.search(r'<span[^>]+id="uc-text"[^>]*>([^<]+)</span>', html_str)
    if match:
        return html_unescape(match.group(1).strip())
    return None

def cleanup_gdrive_copy_later(copy_id, access_token, delay_seconds=7200):
    """Automatically delete the temporary Google Drive file copy after delay."""
    time.sleep(delay_seconds)
    delete_url = f"https://www.googleapis.com/drive/v3/files/{copy_id}"
    headers = {'Authorization': f'Bearer {access_token}'}
    try:
        req = urllib.request.Request(delete_url, headers=headers, method='DELETE')
        with urllib.request.urlopen(req, timeout=15) as resp:
            print(f"Auto-deleted temporary Google Drive copy {copy_id}")
    except Exception as e:
        print(f"Failed to delete temporary Google Drive copy {copy_id}: {e}")

def gdrive_api_copy_and_download(file_id, access_token):
    """Bypass Google Drive quota limit by automatically creating a copy in the user's Drive via API."""
    copy_url = f"https://www.googleapis.com/drive/v3/files/{file_id}/copy"
    headers = {
        'Authorization': f'Bearer {access_token}',
        'Content-Type': 'application/json'
    }
    try:
        req = urllib.request.Request(copy_url, data=b'{}', headers=headers, method='POST')
        with urllib.request.urlopen(req, timeout=20) as resp:
            data = json.loads(resp.read().decode('utf-8'))
            copy_id = data.get('id')
            original_name = data.get('name')
            if copy_id:
                media_url = f"https://www.googleapis.com/drive/v3/files/{copy_id}?alt=media"
                threading.Thread(target=cleanup_gdrive_copy_later, args=(copy_id, access_token, 7200), daemon=True).start()
                return {
                    "directUrl": media_url,
                    "filename": original_name,
                    "fileId": file_id,
                    "authHeader": f"Authorization: Bearer {access_token}"
                }
    except urllib.error.HTTPError as e:
        err_msg = e.read().decode('utf-8', errors='ignore')
        return {"error": f"Google Drive API Error ({e.code}): {err_msg}"}
    except Exception as e:
        return {"error": f"Google Drive API Exception: {str(e)}"}
    return None

def get_fresh_gdrive_access_token():
    settings = get_all_system_settings()
    access_token = settings.get("gdrive_access_token", "").strip()
    refresh_token = settings.get("gdrive_refresh_token", "").strip()

    if refresh_token:
        client_id = settings.get("gdrive_client_id", "").strip() or "407408718192-ptthi26rfd4mctct47v5chg4m698887n.apps.googleusercontent.com"
        client_secret = settings.get("gdrive_client_secret", "").strip()
        try:
            req_data = urllib.parse.urlencode({
                'grant_type': 'refresh_token',
                'refresh_token': refresh_token,
                'client_id': client_id,
                'client_secret': client_secret
            }).encode('utf-8')
            req = urllib.request.Request("https://oauth2.googleapis.com/token", data=req_data, method="POST")
            with urllib.request.urlopen(req, timeout=10) as resp:
                data = json.loads(resp.read().decode('utf-8'))
                new_token = data.get("access_token")
                if new_token:
                    conn = get_db_connection()
                    try:
                        cursor = conn.cursor()
                        cursor.execute('INSERT INTO system_settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value', ("gdrive_access_token", new_token))
                        conn.commit()
                    finally:
                        conn.close()
                    return new_token
        except Exception as e:
            print(f"[GDrive Token] Auto-refresh access token error: {e}")
    return access_token

def resolve_gdrive_download(url):
    file_id = extract_gdrive_id(url)
    if not file_id:
        return {"error": "Invalid Google Drive URL"}
    
    access_token = get_fresh_gdrive_access_token()
    settings = get_all_system_settings()
    cookie_str = settings.get("gdrive_cookie", "").strip()

    cj = http.cookiejar.CookieJar()
    opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(cj))
    headers = {
        'User-Agent': 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36',
        'Accept': 'text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8',
        'Accept-Language': 'en-US,en;q=0.9',
    }
    if cookie_str:
        headers['Cookie'] = cookie_str
    if access_token:
        headers['Authorization'] = f'Bearer {access_token}'

    initial_url = f"https://drive.google.com/uc?id={file_id}&export=download"
    try:
        req = urllib.request.Request(initial_url, headers=headers)
        with opener.open(req, timeout=15) as resp:
            content_type = resp.headers.get('Content-Type', '')
            final_url = resp.geturl()
            disp = resp.headers.get('Content-Disposition', '')
            filename = extract_filename_from_cd(disp)
            
            if 'text/html' not in content_type.lower():
                return {
                    "directUrl": final_url,
                    "filename": filename,
                    "fileId": file_id
                }
            
            html = resp.read().decode('utf-8', errors='ignore')
            
            # Check for Quota Exceeded error
            is_quota_error = 'Quota exceeded' in html or 'too many users' in html.lower() or 'downloadQuotaExceeded' in html
            if is_quota_error and access_token:
                api_res = gdrive_api_copy_and_download(file_id, access_token)
                if api_res and "directUrl" in api_res:
                    return api_res
                elif api_res and "error" in api_res:
                    return {"error": f"Bypass Quota thất bại do Google tạm thời khóa cứng file này 24h (Hard Rate Limit toàn cầu): {api_res['error']}"}
                return {"error": "Google Drive Quota Exceeded: File has been downloaded too many times recently. Please configure Google Drive Access Token in Settings to enable automated API copy bypass."}
            if 'You need access' in html or 'You need permission' in html or 'access-denied' in html:
                return {"error": "Google Drive Access Denied: This file is private or requires permission to access."}
            if 'File does not exist' in html or 'Item has been deleted' in html:
                return {"error": "Google Drive Error: File does not exist or has been deleted."}

            fn = extract_filename_from_html(html) or filename
            
            # Extract confirm parameters from form or link
            confirm_url = None
            form_match = re.search(r'action="(https://drive\.usercontent\.google\.com/download[^"]+)"', html)
            if form_match:
                confirm_url = form_match.group(1).replace('&amp;', '&')
                inputs = re.findall(r'<input[^>]+type="hidden"[^>]+name="([^"]+)"[^>]+value="([^"]*)"', html)
                if inputs:
                    params = {name: val for name, val in inputs}
                    if 'id' not in params:
                        params['id'] = file_id
                    confirm_url = f"https://drive.usercontent.google.com/download?{urllib.parse.urlencode(params)}"
            else:
                link_match = re.search(r'href="(https://drive\.usercontent\.google\.com/download[^"]+)"', html) or \
                             re.search(r'href="(/uc\?export=download[^"]+confirm=[^"&]+)', html)
                if link_match:
                    matched_href = link_match.group(1).replace('&amp;', '&')
                    if matched_href.startswith('/'):
                        confirm_url = "https://drive.google.com" + matched_href
                    else:
                        confirm_url = matched_href
                else:
                    confirm_code = re.search(r'confirm=([a-zA-Z0-9_-]+)', html)
                    if confirm_code:
                        code = confirm_code.group(1)
                        confirm_url = f"https://drive.usercontent.google.com/download?id={file_id}&export=download&confirm={code}"

            if not confirm_url:
                confirm_url = f"https://drive.usercontent.google.com/download?id={file_id}&export=download&confirm=t"

            # Verify confirm URL strictly to ensure it doesn't return Quota Exceeded or HTML error page
            try:
                verify_req = urllib.request.Request(confirm_url, headers=headers)
                with opener.open(verify_req, timeout=12) as verify_resp:
                    v_ct = verify_resp.headers.get('Content-Type', '').lower()
                    v_chunk = verify_resp.read(8192)
                    v_html = v_chunk.decode('utf-8', errors='ignore')
                    if 'text/html' in v_ct or '<!doctype html' in v_html.lower() or '<html' in v_html.lower() or 'quota exceeded' in v_html.lower() or 'sorry, you can' in v_html.lower():
                        if 'quota exceeded' in v_html.lower() or 'too many users' in v_html.lower() or 'downloadquotaexceeded' in v_html.lower():
                            if access_token:
                                api_res = gdrive_api_copy_and_download(file_id, access_token)
                                if api_res and "directUrl" in api_res:
                                    return api_res
                            return {"error": "Google Drive Quota Exceeded: File has been downloaded too many times recently. Please configure Google Drive Access Token in Settings to enable automated API copy bypass."}
                        if 'permission to download' in v_html.lower() or "hasn't given you permission" in v_html.lower() or "haven't given you permission" in v_html.lower() or "can't download file" in v_html.lower():
                            return {"error": "Chủ sở hữu file Google Drive này đã khóa quyền tải về (Chỉ cho phép xem, đã tắt tính năng cho phép người xem tải xuống)."}
                        if 'you need access' in v_html.lower() or 'you need permission' in v_html.lower() or 'access-denied' in v_html.lower():
                            return {"error": "Google Drive Access Denied: File này ở chế độ riêng tư hoặc cần quyền truy cập."}
                        if 'file does not exist' in v_html.lower() or 'item has been deleted' in v_html.lower():
                            return {"error": "Google Drive Error: File không tồn tại hoặc đã bị xóa."}
                        return {"error": "Google Drive trả về trang web HTML thay vì file dữ liệu (Không thể tải về trực tiếp)."}
            except urllib.error.HTTPError as he:
                if he.code == 403:
                    return {"error": "Google Drive 403: Không có quyền truy cập hoặc file bị khóa tải về."}
                elif he.code == 404:
                    return {"error": "Google Drive 404: File không tồn tại hoặc đã bị xóa."}
                return {"error": f"Google Drive HTTP Error {he.code}: {he.reason}"}
            except Exception as e_v:
                return {"error": f"Không thể xác thực link tải Google Drive (lỗi kết nối hoặc hết hạn): {str(e_v)}"}

            return {
                "directUrl": confirm_url,
                "filename": fn,
                "fileId": file_id
            }

    except Exception as e:
        if access_token:
            api_res = gdrive_api_copy_and_download(file_id, access_token)
            if api_res and "directUrl" in api_res:
                return api_res
        return {
            "error": f"Failed to resolve Google Drive link: {str(e)}"
        }

def get_public_gdrive_filename(file_id):
    headers = {
        'User-Agent': 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36',
    }
    try:
        uc_url = f"https://drive.google.com/uc?id={file_id}&export=download"
        req = urllib.request.Request(uc_url, headers=headers)
        with urllib.request.urlopen(req, timeout=8) as resp:
            uc_html = resp.read().decode('utf-8', errors='ignore')
            m = re.search(r'class="uc-name-size"[^>]*><a[^>]*>([^<]+)</a>', uc_html) or \
                re.search(r'class="uc-name-size"[^>]*>([^<]+)<', uc_html) or \
                re.search(r'<span[^>]+id="uc-text"[^>]*>([^<]+)</span>', uc_html)
            if m:
                return html_unescape(urllib.parse.unquote(m.group(1).strip()))
    except Exception:
        pass

    try:
        view_url = f"https://drive.google.com/file/d/{file_id}/view"
        req = urllib.request.Request(view_url, headers=headers)
        with urllib.request.urlopen(req, timeout=8) as resp:
            html_text = resp.read().decode('utf-8', errors='ignore')
            m = re.search(r'<meta property="og:title" content="([^"]+)">', html_text)
            if m:
                name = html_unescape(urllib.parse.unquote(m.group(1).strip()))
                if name and not name.lower().startswith('google drive'):
                    return name
            t = re.search(r'<title>([^<]+)</title>', html_text)
            if t:
                title = html_unescape(urllib.parse.unquote(t.group(1).replace(' - Google Drive', '').strip()))
                if title and not title.lower().startswith('google drive'):
                    return title
    except Exception:
        pass
    return None

def add_to_gdrive_queue(url, filename=None):
    if not url:
        return False
    
    if not filename:
        file_id = extract_gdrive_id(url)
        if file_id:
            access_token = get_fresh_gdrive_access_token()
            if access_token:
                try:
                    meta_req = urllib.request.Request(
                        f"https://www.googleapis.com/drive/v3/files/{file_id}?fields=name",
                        headers={"Authorization": f"Bearer {access_token}"}
                    )
                    with urllib.request.urlopen(meta_req, timeout=5) as meta_resp:
                        meta_data = json.loads(meta_resp.read().decode('utf-8'))
                        filename = meta_data.get("name")
                except Exception:
                    pass
            if not filename:
                filename = get_public_gdrive_filename(file_id)

    # If the file is already completed on disk, mark as completed immediately!
    is_done = is_file_completed_on_disk(filename) if filename else False
    st = 'completed' if is_done else 'pending'

    now_ts = int(time.time())
    conn = get_db_connection()
    try:
        cursor = conn.cursor()
        # Check if an existing row matches this url or canonical file_id or filename
        file_id = extract_gdrive_id(url)
        exist_id = None
        if file_id:
            cursor.execute("SELECT id FROM gdrive_retry_queue WHERE url LIKE ?", (f"%{file_id}%",))
            r = cursor.fetchone()
            if r:
                exist_id = r["id"]
        if not exist_id and filename:
            cursor.execute("SELECT id FROM gdrive_retry_queue WHERE filename = ?", (filename,))
            r = cursor.fetchone()
            if r:
                exist_id = r["id"]

        if exist_id:
            cursor.execute('''
                UPDATE gdrive_retry_queue
                SET status = ?, last_tried = ?, filename = COALESCE(?, filename), url = ?
                WHERE id = ?
            ''', (st, now_ts, filename, url, exist_id))
        else:
            cursor.execute('''
                INSERT INTO gdrive_retry_queue (url, filename, added_at, last_tried, status)
                VALUES (?, ?, ?, ?, ?)
                ON CONFLICT(url) DO UPDATE SET status=excluded.status, last_tried=excluded.last_tried, filename=COALESCE(excluded.filename, gdrive_retry_queue.filename)
            ''', (url, filename, now_ts, now_ts, st))
        conn.commit()
        if not is_done:
            gdrive_queue_event.set()
        return True
    except Exception as e:
        print(f"Error adding to gdrive_retry_queue: {e}")
        return False
    finally:
        conn.close()

def get_gdrive_queue():
    conn = get_db_connection()
    try:
        cursor = conn.cursor()
        cursor.execute("SELECT id, url, filename, added_at, last_tried, attempts, status, error FROM gdrive_retry_queue WHERE status = 'pending' ORDER BY added_at DESC")
        rows = cursor.fetchall()
        result = []
        seen_keys = set()
        for r in rows:
            fn = r["filename"]
            url = r["url"]
            if fn and is_file_completed_on_disk(fn):
                cursor.execute("UPDATE gdrive_retry_queue SET status = 'completed', error = NULL WHERE id = ?", (r["id"],))
                continue
            fid = extract_gdrive_id(url) if url else None
            key = fid.lower() if fid else (fn.lower() if fn else str(r["id"]))
            if key in seen_keys:
                cursor.execute("DELETE FROM gdrive_retry_queue WHERE id = ?", (r["id"],))
                continue
            seen_keys.add(key)
            result.append(dict(r))
        conn.commit()
        return result
    except Exception as e:
        print(f"Error reading gdrive_retry_queue: {e}")
        return []
    finally:
        conn.close()

def delete_from_gdrive_queue(qid):
    conn = get_db_connection()
    try:
        cursor = conn.cursor()
        cursor.execute("SELECT url, filename FROM gdrive_retry_queue WHERE id = ? OR url = ?", (qid, qid))
        row = cursor.fetchone()
        if row:
            url, fn = row["url"], row["filename"]
            fid = extract_gdrive_id(url) if url else None
            if fid:
                cursor.execute("DELETE FROM gdrive_retry_queue WHERE url LIKE ?", (f"%{fid}%",))
            if fn:
                cursor.execute("DELETE FROM gdrive_retry_queue WHERE filename = ?", (fn,))
        cursor.execute("DELETE FROM gdrive_retry_queue WHERE id = ? OR url = ?", (qid, qid))
        conn.commit()
        return True
    except Exception:
        return False
    finally:
        conn.close()

def retry_gdrive_queue_item(qid):
    conn = get_db_connection()
    try:
        cursor = conn.cursor()
        cursor.execute("SELECT id, url, filename FROM gdrive_retry_queue WHERE id = ? OR url = ?", (qid, qid))
        row = cursor.fetchone()
        if not row:
            return {"error": "Item not found in queue"}
        
        g_url = row["url"]
        res = resolve_gdrive_download(g_url)
        now_ts = int(time.time())
        if res and "directUrl" in res:
            header_str = None
            if "authHeader" in res:
                header_str = f"User-Agent: Mozilla/5.0 (Windows NT 10.0; Win64; x64)\r\n{res['authHeader']}"
            fn = res.get("filename") or row["filename"]
            gid = send_to_aria2(res["directUrl"], filename=fn, header_str=header_str)
            cursor.execute("UPDATE gdrive_retry_queue SET status = 'downloading', last_tried = ?, error = NULL WHERE id = ?", (now_ts, row["id"]))
            conn.commit()
            return {"success": True, "downloadStarted": True, "gid": gid}
        else:
            err_text = res.get("error", "Google vẫn đang áp dụng giới hạn Quota 24h") if isinstance(res, dict) else "Unknown error"
            cursor.execute("UPDATE gdrive_retry_queue SET attempts = attempts + 1, last_tried = ?, error = ? WHERE id = ?", (now_ts, err_text, row["id"]))
            conn.commit()
            return {"success": False, "error": err_text}
    finally:
        conn.close()

_TV_EPISODE_RE = re.compile(
    r'(?:^|[\s._\-\[\(])(?:s(\d{1,2})\.?e(\d{1,3})|(\d{1,2})x(\d{2}))(?:[\s._\-\]\[]|$)',
    re.IGNORECASE,
)
_TV_SEASON_RE = re.compile(
    r'(?:^|[\s._\-\[\(])(?:season[\s._-]*(\d{1,2})|s(\d{1,2})(?=[\s._-]*(?:1080p|720p|2160p|4k|uhd|web|hdtv|bluray|bdrip|x264|x265|hevc|complete|pack|multi|$))|complete[\s._-]+series)(?:[\s._\-\]\[]|$)',
    re.IGNORECASE,
)


def is_tv_show_name(name):
    """Return True if a release title or filename looks like a TV series or episode."""
    if not name:
        return False
    return bool(_TV_EPISODE_RE.search(name) or _TV_SEASON_RE.search(name))


def _sanitize_folder_segment(segment):
    """Strip unsafe path characters and normalize whitespace for a folder name."""
    cleaned = re.sub(r'[<>:"/\\|?*\x00-\x1f]', ' ', segment or '')
    cleaned = re.sub(r'\s+', ' ', cleaned).strip(' .-_')
    return cleaned


def _normalize_show_key(name):
    """Normalize a show name (ignoring trailing year and punctuation) for folder matching."""
    without_year = re.sub(r'\(\s*(?:19|20)\d{2}\s*\)\s*$', '', name or '')
    return re.sub(r'[^a-z0-9]', '', without_year.lower())


def parse_tv_show_info(name):
    """Extract (show_name, year, season_num, is_episode) from a TV release title or filename."""
    raw = (name or '').strip()
    # Strip known media/torrent file extension before parsing
    raw = re.sub(r'\.(?:mkv|mp4|avi|mov|flv|wmv|webm|ts|m4v|torrent)$', '', raw, flags=re.IGNORECASE)

    ep_match = _TV_EPISODE_RE.search(raw)
    season_match = None if ep_match else _TV_SEASON_RE.search(raw)
    marker = ep_match or season_match

    is_episode = bool(ep_match)
    season_num = None
    if ep_match:
        season_num = int(ep_match.group(1) or ep_match.group(3))
        prefix = raw[:ep_match.start()]
    elif season_match:
        s_val = season_match.group(1) or season_match.group(2)
        season_num = int(s_val) if s_val else None
        prefix = raw[:season_match.start()]
    else:
        prefix = raw

    # Remove release tags/codec noise if no Sxx marker was found
    if not marker:
        codec_match = re.search(r'(?i)[\s._\-\[\(](?:1080p|720p|2160p|4k|uhd|web-?dl|webrip|bluray|bdrip|hdrip|hdtv|x264|x265|hevc)', prefix)
        if codec_match:
            prefix = prefix[:codec_match.start()]

    year = None
    year_match = re.search(r'[\s._\-\(\[]((?:19|20)\d{2})[\s._\-\)\]]*$', prefix)
    if year_match:
        year = year_match.group(1)
        prefix = prefix[:year_match.start()]

    # Remove bracketed prefixes/suffixes like [EZTV]
    prefix = re.sub(r'\[[^\]]*\]', ' ', prefix)
    prefix = re.sub(r'[._]+', ' ', prefix)
    show_name = _sanitize_folder_segment(prefix)

    # Title-case only if the name has no uppercase letters or is all uppercase
    if show_name and (show_name.islower() or show_name.isupper()):
        show_name = show_name.title()

    return show_name, year, season_num, is_episode


def resolve_media_dir(title, category='', base_dir='/downloads'):
    """Resolve the Jellyfin-compatible download directory under base_dir."""
    clean_base = (base_dir or '/downloads').rstrip('/\\') or '/downloads'
    cat_lower = (category or '').strip().lower()

    if cat_lower in ('games', 'trending games'):
        return f"{clean_base}/Games"

    is_tv = cat_lower in ('tv', 'tv series', 'tv shows', 'tvshows') or is_tv_show_name(title)
    if not is_tv:
        return f"{clean_base}/Movies"

    tv_root = os.path.join(clean_base, "TV Shows")
    show_name, year, season_num, is_episode = parse_tv_show_info(title)
    if not show_name:
        return f"{clean_base}/TV Shows"

    # Match existing series folder in TV Shows (e.g. "VisionQuest (2026)" for "visionquest.s01e03...")
    target_key = _normalize_show_key(show_name)
    matched_folder = None
    if target_key and os.path.isdir(tv_root):
        try:
            for entry in sorted(os.listdir(tv_root)):
                full_entry = os.path.join(tv_root, entry)
                if os.path.isdir(full_entry) and _normalize_show_key(entry) == target_key:
                    matched_folder = entry
                    break
        except Exception:
            pass

    show_folder = matched_folder or (f"{show_name} ({year})" if year else show_name)
    show_folder = _sanitize_folder_segment(show_folder) or "TV Show"

    if is_episode and season_num is not None:
        return f"{clean_base}/TV Shows/{show_folder}/Season {season_num:02d}"
    return f"{clean_base}/TV Shows/{show_folder}"


def send_to_aria2(direct_url, filename=None, header_str=None):
    secret = os.environ.get('ARIA2_RPC_SECRET')
    aria2_port = os.environ.get('ARIA2_RPC_PORT', '6800')
    url = f"http://127.0.0.1:{aria2_port}/jsonrpc"

    opts = {}
    if filename:
        opts["out"] = filename
    if header_str:
        opts["header"] = header_str
    else:
        opts["header"] = "User-Agent: Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36"

    if filename:
        fn_lower = filename.lower()
        if any(ext in fn_lower for ext in ['.mkv', '.mp4', '.avi', '.mov', '.webm', '.m4v', '.ts']):
            opts["dir"] = resolve_media_dir(filename, base_dir="/downloads")
        elif any(ext in fn_lower for ext in ['.iso', '.zip', '.rar', '.exe']):
            opts["dir"] = "/downloads/Games"

    params = [f"token:{secret}"] if secret else []
    params.extend([[direct_url], opts])

    payload = {
        "jsonrpc": "2.0",
        "id": "gdrive_auto_downloader",
        "method": "aria2.addUri",
        "params": params
    }
    headers = {"Content-Type": "application/json"}
    req = urllib.request.Request(url, data=json.dumps(payload).encode('utf-8'), headers=headers, method="POST")
    with urllib.request.urlopen(req, timeout=10) as resp:
        res = json.loads(resp.read().decode('utf-8'))
        return res.get("result")

def gdrive_queue_poller():
    """Periodically checks pending Google Drive URLs in gdrive_retry_queue every 30 minutes."""
    time.sleep(15)
    while True:
        try:
            items = get_gdrive_queue()  # Already filtered WHERE status = 'pending'
            for item in items:
                qid = item["id"]
                g_url = item["url"]
                fn = item.get("filename")
                if fn and is_file_completed_on_disk(fn):
                    conn = get_db_connection()
                    try:
                        cursor = conn.cursor()
                        cursor.execute("UPDATE gdrive_retry_queue SET status = 'completed', error = NULL WHERE id = ?", (qid,))
                        conn.commit()
                    finally:
                        conn.close()
                    continue

                res = resolve_gdrive_download(g_url)
                now_ts = int(time.time())

                if res and "directUrl" in res:
                    header_str = None
                    if "authHeader" in res:
                        header_str = f"User-Agent: Mozilla/5.0 (Windows NT 10.0; Win64; x64)\r\n{res['authHeader']}"
                    
                    fn = res.get("filename") or item.get("filename")
                    gid = send_to_aria2(res["directUrl"], filename=fn, header_str=header_str)
                    
                    conn = get_db_connection()
                    try:
                        cursor = conn.cursor()
                        cursor.execute("UPDATE gdrive_retry_queue SET status = 'downloading', last_tried = ?, error = NULL WHERE id = ?", (now_ts, qid))
                        conn.commit()
                    finally:
                        conn.close()
                    print(f"[GDrive Auto-Queue] Successfully resolved & started download for {g_url} (GID: {gid})")
                else:
                    err_text = res.get("error", "Quota limit still active") if isinstance(res, dict) else "Unknown error"
                    conn = get_db_connection()
                    try:
                        cursor = conn.cursor()
                        cursor.execute("UPDATE gdrive_retry_queue SET attempts = attempts + 1, last_tried = ?, error = ? WHERE id = ?", (now_ts, err_text, qid))
                        conn.commit()
                    finally:
                        conn.close()
                time.sleep(2)
        except Exception as e:
            print(f"[GDrive Auto-Queue] Error in poller: {e}")

        # Sleep for 30 minutes, or wake up immediately if a new Google Drive task is queued or errored
        gdrive_queue_event.wait(timeout=1800)
        gdrive_queue_event.clear()

def auto_retry_poller():
    """Periodically checks and retries failed retryable downloads (torrents, direct URLs) with exponential backoff."""
    time.sleep(10)
    while True:
        try:
            now = int(time.time())
            conn = get_db_connection()
            try:
                cursor = conn.cursor()
                cursor.execute("""
                    SELECT id, gid, name, uri, dir, attempts, max_attempts
                    FROM auto_retry_tasks
                    WHERE status = 'pending' AND next_retry <= ?
                """, (now,))
                tasks = cursor.fetchall()
            finally:
                conn.close()

            for task in tasks:
                tid = task["id"]
                uri = task["uri"]
                task_dir = task["dir"] or "/downloads"
                opts = {"dir": task_dir}
                res = call_aria2_rpc("aria2.addUri", [[uri], opts])
                conn = get_db_connection()
                try:
                    cursor = conn.cursor()
                    if res and "result" in res:
                        new_gid = res["result"]
                        cursor.execute("""
                            UPDATE auto_retry_tasks
                            SET status = 'retrying', gid = ?, last_attempt = ?
                            WHERE id = ?
                        """, (new_gid, now, tid))
                        print(f"[Auto-Retry] Successfully resubmitted '{task['name']}' to Aria2 (New GID: {new_gid}, attempt {task['attempts']}/{task['max_attempts']})")
                    else:
                        err_str = str(res.get("error", "RPC addUri failed")) if res else "RPC call failed"
                        cursor.execute("""
                            UPDATE auto_retry_tasks
                            SET status = 'pending', next_retry = ? + 60, error_message = ?
                            WHERE id = ?
                        """, (now, err_str, tid))
                    conn.commit()
                finally:
                    conn.close()
                time.sleep(1)
        except Exception as e:
            print(f"[Auto-Retry] Error in auto_retry_poller: {e}")

        time.sleep(5)



class DiskSpaceHandler(BaseHTTPRequestHandler):
    def _send_cors_headers(self):
        self.send_header('Access-Control-Allow-Origin', '*')
        self.send_header('Access-Control-Allow-Methods', 'GET, POST, OPTIONS')
        self.send_header('Access-Control-Allow-Headers', 'Content-Type, Authorization')

    def _send_json(self, data, status=200):
        self.send_response(status)
        self.send_header('Content-Type', 'application/json')
        self._send_cors_headers()
        self.end_headers()
        self.wfile.write(json.dumps(data).encode('utf-8'))

    def do_OPTIONS(self):
        self.send_response(200)
        self._send_cors_headers()
        self.end_headers()

    def check_auth(self):
        secret = os.environ.get('ARIA2_RPC_SECRET')
        if not secret:
            return True
        
        auth_header = self.headers.get('Authorization')
        if not auth_header or not auth_header.startswith('Bearer '):
            self.send_response(401)
            self.send_header('Content-Type', 'application/json')
            self._send_cors_headers()
            self.end_headers()
            self.wfile.write(json.dumps({"error": "Unauthorized"}).encode('utf-8'))
            return False
        
        token = auth_header[7:]
        if token != secret:
            self.send_response(401)
            self.send_header('Content-Type', 'application/json')
            self._send_cors_headers()
            self.end_headers()
            self.wfile.write(json.dumps({"error": "Unauthorized"}).encode('utf-8'))
            return False
        
        return True

    def do_GET(self):
        if self.path == '/api/disk':
            if not self.check_auth():
                return
            try:
                # Query disk usage for the /downloads mount
                total, used, free = shutil.disk_usage("/downloads")
                data = {
                    "total": total,
                    "used": used,
                    "free": free
                }
                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps(data).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path == '/api/settings':
            if not self.check_auth():
                return
            try:
                settings = get_all_system_settings()
                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps(settings).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path == '/api/history':
            if not self.check_auth():
                return
            try:
                records = fetch_history()
                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps(records).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path.startswith('/api/file-hash/status'):
            if not self.check_auth():
                return
            try:
                query = parse_qs(urlparse(self.path).query)
                path_list = query.get('path')
                file_path = path_list[0] if path_list else None
                
                if not file_path:
                    self.send_response(400)
                    self.send_header('Content-Type', 'application/json')
                    self._send_cors_headers()
                    self.end_headers()
                    self.wfile.write(json.dumps({"error": "Missing path parameter"}).encode('utf-8'))
                    return
                    
                with hash_jobs_lock:
                    job = hash_jobs.get(file_path, {"status": "not_started"})
                    
                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps(job).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path.startswith('/api/search'):
            if not self.check_auth():
                return
            try:
                query_params = parse_qs(urlparse(self.path).query)
                q = query_params.get('q', [''])[0]
                cat = query_params.get('cat', [''])[0]

                if not q:
                    result = {"error": "Missing search query parameter 'q'", "results": []}
                else:
                    result = search_jackett(q, categories=cat if cat else None)

                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps(result).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path.startswith('/api/trending'):
            if not self.check_auth():
                return
            try:
                query_params = parse_qs(urlparse(self.path).query)
                cat = query_params.get('cat', ['all'])[0]
                force = query_params.get('force', ['false'])[0].lower() in ('true', '1')
                omdb_key = (self.headers.get('X-OMDb-API-Key') or self.headers.get('x-omdb-api-key') or '').strip() or OMDB_API_KEY
                result = get_trending(cat, omdb_key, force_refresh=force)

                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps(result).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path.startswith('/api/resolve-media-dir'):
            if not self.check_auth():
                return
            try:
                query_params = parse_qs(urlparse(self.path).query)
                title = query_params.get('title', [''])[0]
                category = query_params.get('category', [''])[0]
                base_dir = query_params.get('base_dir', ['/downloads'])[0] or '/downloads'
                # Keep base_dir inside /downloads
                if not base_dir.startswith('/downloads'):
                    base_dir = '/downloads'
                resolved = resolve_media_dir(title, category=category, base_dir=base_dir)
                media_type = 'tv' if (category.lower() in ('tv', 'tv series', 'tv shows', 'tvshows') or is_tv_show_name(title)) else ('games' if category.lower() in ('games', 'trending games') else 'movies')
                result = {"dir": resolved, "mediaType": media_type}

                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps(result).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path.startswith('/api/resolve-torrent'):
            if not self.check_auth():
                return
            try:
                query_params = parse_qs(urlparse(self.path).query)
                target_url = query_params.get('url', [''])[0]
                if not target_url:
                    result = {"error": "Missing 'url' query parameter"}
                else:
                    result = resolve_jackett_torrent_link(target_url)

                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps(result).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path.startswith('/api/resolve-gdrive'):
            if not self.check_auth():
                return
            try:
                query_params = parse_qs(urlparse(self.path).query)
                target_url = query_params.get('url', [''])[0]
                if not target_url:
                    result = {"error": "Missing 'url' query parameter"}
                else:
                    file_id = extract_gdrive_id(target_url)
                    force = query_params.get('force', ['0'])[0].lower() in ('1', 'true')
                    
                    conn = get_db_connection()
                    try:
                        cursor = conn.cursor()
                        # 1. Check if already in gdrive_retry_queue (status='pending')
                        cursor.execute("SELECT id, filename, attempts FROM gdrive_retry_queue WHERE status = 'pending' AND (url = ? OR url LIKE ?)", (target_url, f"%{file_id}%"))
                        existing_q = cursor.fetchone()
                        if existing_q and not force:
                            result = {
                                "alreadyQueued": True,
                                "filename": existing_q["filename"],
                                "queueMessage": f"Tệp '{existing_q['filename'] or 'Google Drive'}' đã có sẵn trong Hàng chờ Google Drive (đang đợi mở Quota)!"
                            }
                        else:
                            # 2. Check if file is already completed
                            guessed_fn = get_public_gdrive_filename(file_id) if file_id else None
                            is_completed = False
                            if guessed_fn:
                                cursor.execute("SELECT name FROM download_history WHERE name = ? AND status = 'complete' LIMIT 1", (guessed_fn,))
                                if cursor.fetchone():
                                    is_completed = True
                                elif os.path.exists("/downloads"):
                                    for root, dirs, files in os.walk("/downloads"):
                                        if guessed_fn in files and not os.path.exists(os.path.join(root, f"{guessed_fn}.aria2")):
                                            is_completed = True
                                            break
                            if is_completed and not force:
                                result = {
                                    "alreadyCompleted": True,
                                    "filename": guessed_fn,
                                    "message": f"Tệp '{guessed_fn}' đã được tải hoàn tất trước đó rồi!"
                                }
                            else:
                                result = resolve_gdrive_download(target_url)
                                if result and "error" in result:
                                    fn = result.get("filename") or guessed_fn
                                    add_to_gdrive_queue(target_url, filename=fn)
                                    result["autoQueued"] = True
                                    result["queueMessage"] = "Link Google Drive bị dính 24h Quota. Hệ thống đã TỰ ĐỘNG THÊM VÀO HÀNG CHỜ và sẽ tự động kiểm tra mỗi 30 phút để khởi chạy download ngay khi Google mở lại Quota!"
                    finally:
                        conn.close()

                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps(result).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path == '/api/gdrive-queue':
            if not self.check_auth():
                return
            try:
                queue_data = get_gdrive_queue()
                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps(queue_data).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path == '/api/jackett-status':
            if not self.check_auth():
                return
            try:
                result = get_jackett_status()
                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps(result).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        else:
            self.send_response(404)
            self.end_headers()

    def do_POST(self):
        if self.path == '/api/settings':
            if not self.check_auth():
                return
            try:
                content_length_str = self.headers.get('Content-Length')
                content_length = int(content_length_str) if content_length_str else 0
                if content_length > 1048576:
                    self.send_response(413)
                    self.send_header('Content-Type', 'application/json')
                    self._send_cors_headers()
                    self.end_headers()
                    self.wfile.write(json.dumps({"error": "Payload too large"}).encode('utf-8'))
                    return
                
                post_data = self.rfile.read(content_length)
                req_data = json.loads(post_data.decode('utf-8'))
                
                conn = get_db_connection()
                try:
                    cursor = conn.cursor()
                    for k, v in req_data.items():
                        cursor.execute('INSERT INTO system_settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value', (k, str(v)))
                    conn.commit()
                    self.send_response(200)
                    self.send_header('Content-Type', 'application/json')
                    self._send_cors_headers()
                    self.end_headers()
                    self.wfile.write(json.dumps({"success": True}).encode('utf-8'))
                finally:
                    conn.close()
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path == '/api/delete-files':
            if not self.check_auth():
                return
            try:
                content_length_str = self.headers.get('Content-Length')
                if content_length_str:
                    try:
                        content_length = int(content_length_str)
                    except ValueError:
                        content_length = 0
                else:
                    content_length = 0

                if content_length > 1048576:
                    self.send_response(413)
                    self.send_header('Content-Type', 'application/json')
                    self._send_cors_headers()
                    self.end_headers()
                    self.wfile.write(json.dumps({"error": "Payload too large"}).encode('utf-8'))
                    return

                post_data = self.rfile.read(content_length)
                req_data = json.loads(post_data.decode('utf-8'))
                file_paths = req_data.get("files", [])
                
                deleted_paths = []
                errors = []
                
                downloads_dir = os.path.realpath("/downloads")
                
                for path in file_paths:
                    if not path:
                      continue
                      
                    # Security checks: ensure path starts with /downloads
                    # Normalizing path using realpath
                    real_path = os.path.realpath(path)
                    
                    # Security check: ensure path is strictly inside downloads_dir and NOT the downloads_dir itself
                    if not real_path.startswith(downloads_dir + os.sep) or real_path == downloads_dir:
                        errors.append(f"Forbidden path: {path}")
                        continue
                        
                    if os.path.exists(real_path) or os.path.islink(real_path):
                        try:
                            if os.path.islink(real_path):
                                os.unlink(real_path)
                                deleted_paths.append(real_path)
                            elif os.path.isdir(real_path):
                                shutil.rmtree(real_path)
                                deleted_paths.append(real_path)
                            else:
                                os.remove(real_path)
                                deleted_paths.append(real_path)
                                
                                # Clean up parent directory if empty (and not /downloads itself)
                                parent = os.path.dirname(real_path)
                                if parent != downloads_dir and parent.startswith(downloads_dir + os.sep) and os.path.exists(parent) and not os.listdir(parent):
                                    shutil.rmtree(parent)
                                    deleted_paths.append(parent)
                        except Exception as file_err:
                            errors.append(f"Error deleting {path}: {str(file_err)}")
                            
                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({
                    "deleted": deleted_paths,
                    "errors": errors
                }).encode('utf-8'))
                
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path == '/api/history/delete':
            if not self.check_auth():
                return
            try:
                content_length_str = self.headers.get('Content-Length')
                content_length = int(content_length_str) if content_length_str else 0
                if content_length > 1048576:
                    self.send_response(413)
                    self.send_header('Content-Type', 'application/json')
                    self._send_cors_headers()
                    self.end_headers()
                    self.wfile.write(json.dumps({"error": "Payload too large"}).encode('utf-8'))
                    return
                
                post_data = self.rfile.read(content_length)
                req_data = json.loads(post_data.decode('utf-8'))
                gid = req_data.get("gid")
                if not gid:
                    self.send_response(400)
                    self.send_header('Content-Type', 'application/json')
                    self._send_cors_headers()
                    self.end_headers()
                    self.wfile.write(json.dumps({"error": "Missing gid"}).encode('utf-8'))
                    return
                
                deleted = delete_history_record(gid)
                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"success": deleted}).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path == '/api/history/clear':
            if not self.check_auth():
                return
            try:
                content_length_str = self.headers.get('Content-Length')
                content_length = int(content_length_str) if content_length_str else 0
                if content_length > 0:
                    self.rfile.read(content_length)
                
                clear_history()
                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"success": True}).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path == '/api/file-hash':
            if not self.check_auth():
                return
            try:
                content_length_str = self.headers.get('Content-Length')
                content_length = int(content_length_str) if content_length_str else 0
                if content_length > 1048576:
                    self.send_response(413)
                    self.send_header('Content-Type', 'application/json')
                    self._send_cors_headers()
                    self.end_headers()
                    self.wfile.write(json.dumps({"error": "Payload too large"}).encode('utf-8'))
                    return
                    
                post_data = self.rfile.read(content_length)
                req_data = json.loads(post_data.decode('utf-8'))
                file_path = req_data.get("path")
                
                if not file_path:
                    self.send_response(400)
                    self.send_header('Content-Type', 'application/json')
                    self._send_cors_headers()
                    self.end_headers()
                    self.wfile.write(json.dumps({"error": "Missing path"}).encode('utf-8'))
                    return
                    
                # Security check
                downloads_dir = os.path.realpath("/downloads")
                real_path = os.path.realpath(file_path)
                if not (real_path.startswith(downloads_dir + os.sep) or real_path == downloads_dir):
                    self._send_json({"error": "Forbidden path"}, status=403)
                    return
                    
                if not os.path.exists(real_path) or os.path.isdir(real_path):
                    self.send_response(404)
                    self.send_header('Content-Type', 'application/json')
                    self._send_cors_headers()
                    self.end_headers()
                    self.wfile.write(json.dumps({"error": "File not found"}).encode('utf-8'))
                    return
                
                with hash_jobs_lock:
                    job = hash_jobs.get(real_path)
                    if not job or job.get("status") in ["failed", "completed"]:
                        hash_jobs[real_path] = {"status": "processing", "progress": 0}
                        t = threading.Thread(target=calculate_sha256_thread, args=(real_path,), daemon=True)
                        t.start()
                        job = hash_jobs[real_path]
                        
                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps(job).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path == '/api/gdrive-queue/delete':
            if not self.check_auth():
                return
            try:
                content_length_str = self.headers.get('Content-Length')
                content_length = int(content_length_str) if content_length_str else 0
                if content_length > 0:
                    post_data = self.rfile.read(content_length)
                    req_data = json.loads(post_data.decode('utf-8'))
                    qid = req_data.get("id") or req_data.get("url")
                    delete_from_gdrive_queue(qid)
                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"success": True}).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        elif self.path == '/api/gdrive-queue/retry':
            if not self.check_auth():
                return
            try:
                content_length_str = self.headers.get('Content-Length')
                content_length = int(content_length_str) if content_length_str else 0
                if content_length > 0:
                    post_data = self.rfile.read(content_length)
                    req_data = json.loads(post_data.decode('utf-8'))
                    qid = req_data.get("id") or req_data.get("url")
                    retry_res = retry_gdrive_queue_item(qid)
                    self.send_response(200)
                    self.send_header('Content-Type', 'application/json')
                    self._send_cors_headers()
                    self.end_headers()
                    self.wfile.write(json.dumps(retry_res).encode('utf-8'))
                else:
                    self.send_response(400)
                    self.send_header('Content-Type', 'application/json')
                    self._send_cors_headers()
                    self.end_headers()
                    self.wfile.write(json.dumps({"error": "Missing payload"}).encode('utf-8'))
            except Exception as e:
                self.send_response(500)
                self.send_header('Content-Type', 'application/json')
                self._send_cors_headers()
                self.end_headers()
                self.wfile.write(json.dumps({"error": str(e)}).encode('utf-8'))
        else:
            self.send_response(404)
            self.end_headers()

def run(port=8080):
    init_db()
    t = threading.Thread(target=background_poller, daemon=True)
    t.start()
    
    # Start the trending poller to pre-fetch data every 6 hours
    t2 = threading.Thread(target=trending_poller, daemon=True)
    t2.start()

    # Start the tracker updater poller to auto-update public trackers daily
    t3 = threading.Thread(target=tracker_updater_poller, daemon=True)
    t3.start()

    # Start the Google Drive auto-retry poller to automatically retry Quota Exceeded links every 30 mins
    t4 = threading.Thread(target=gdrive_queue_poller, daemon=True)
    t4.start()

    # Start the generic auto-retry poller for retryable errors (network, timeout, server)
    t5 = threading.Thread(target=auto_retry_poller, daemon=True)
    t5.start()
    
    server_address = ('127.0.0.1', port)
    httpd = ThreadingHTTPServer(server_address, DiskSpaceHandler)
    print(f"Starting disk space API on port {port}...")
    httpd.serve_forever()

if __name__ == '__main__':
    run()
