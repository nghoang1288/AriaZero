import type { Aria2Task } from '../useAria2';
import { apiFetch } from './api';

export function getTaskName(task: Aria2Task): string {
  if (task.bittorrent?.info?.name) {
    return task.bittorrent.info.name;
  }
  const filePath = task.files?.[0]?.path;
  if (filePath) {
    const parts = filePath.split(/[/\\]/);
    const name = parts[parts.length - 1];
    if (name) return name;
  }
  const uri = task.files?.[0]?.uris?.[0]?.uri;
  if (uri) {
    const parts = uri.split('/');
    const name = parts[parts.length - 1].split('?')[0];
    if (name) return decodeURIComponent(name);
  }
  return 'Downloading Task...';
}

export function getFileExtension(filename: string): string {
  const name = filename.toLowerCase();
  const parts = name.split('.');
  return parts.length > 1 ? parts[parts.length - 1] : '';
}

export const isVideo = (ext: string) =>
  ['mp4', 'mkv', 'avi', 'mov', 'flv', 'wmv', 'webm'].includes(ext.toLowerCase());

export const isAudio = (ext: string) =>
  ['mp3', 'wav', 'flac', 'aac', 'm4a', 'ogg'].includes(ext.toLowerCase());

export const isDoc = (ext: string) =>
  ['pdf', 'docx', 'doc', 'xls', 'xlsx', 'ppt', 'pptx', 'txt', 'epub'].includes(ext.toLowerCase());

export const isSoftware = (ext: string) =>
  ['exe', 'msi', 'dmg', 'pkg', 'deb', 'rpm', 'apk', 'zip', 'rar', '7z', 'tar', 'gz'].includes(ext.toLowerCase());

export const isTorrent = (task: Aria2Task) => {
  return !!task.bittorrent && Object.keys(task.bittorrent).length > 0;
};

// A task is seeding if it is active, is a torrent, and completedLength >= totalLength
export const isTaskSeeding = (task: Aria2Task) => {
  const hasBt = !!task.bittorrent && Object.keys(task.bittorrent).length > 0;
  return task.status === 'active' && 
    hasBt && 
    Number(task.totalLength) > 0 && 
    Number(task.completedLength) >= Number(task.totalLength);
};

// A torrent is completed (can be seeding or seeding-paused/complete)
export const isTorrentCompleted = (task: Aria2Task) => {
  const hasBt = !!task.bittorrent && Object.keys(task.bittorrent).length > 0;
  return hasBt && 
    Number(task.totalLength) > 0 && 
    Number(task.completedLength) >= Number(task.totalLength);
};

// Identify completed metadata tasks to hide them
export const isMetadataTask = (task: Aria2Task) => {
  // Do not hide active or waiting metadata downloads
  if (task.status === 'active' || task.status === 'waiting') {
    return false;
  }
  const name = getTaskName(task).toLowerCase();
  const hasBt = !!task.bittorrent && Object.keys(task.bittorrent).length > 0;
  return name.includes('[metadata]') || 
         name.includes('metadata') ||
         task.followedBy !== undefined ||
         (hasBt && !task.bittorrent?.info);
};

export function isVideoName(filename: string): boolean {
  if (!filename) return false;
  const lower = filename.toLowerCase();
  // Check extensions anywhere in filename (e.g. .mkv.aria2, title.mkv[EZTV], etc.)
  if (/\.(mkv|mp4|avi|mov|flv|wmv|webm|ts|m4v|iso|vob|m2ts)(\b|\[|\.|\s|_|-|$)/i.test(lower)) return true;
  // Check typical scene release / media tags (e.g. 1080p, 720p, 2160p, 4k, bluray, web-dl, s01e02, hevc, etc.)
  if (/(1080p|720p|2160p|4k|uhd|web-?dl|webrip|bluray|bdrip|hdrip|dvdrip|h\.?264|x\.?264|h\.?265|x\.?265|hevc|ddp\d?\.?\d?|dts|remux|s\d{1,2}e\d{1,2}|season\s*\d+|\be\d{1,2}\b)/i.test(lower)) return true;
  return false;
}

export function filterTaskByCategory(task: Aria2Task, category: string): boolean {
  if (isMetadataTask(task)) return false;
  const name = getTaskName(task);
  const ext = getFileExtension(name);
  switch (category) {
    case 'active':
      return (task.status === 'active' || task.status === 'waiting') && !isTorrentCompleted(task);
    case 'completed':
      return task.status === 'complete' || isTorrentCompleted(task);
    case 'error':
      return task.status === 'error';
    case 'torrents':
      return isTorrent(task);
    case 'video':
      return isVideo(ext) || isVideoName(name);
    case 'audio':
      return isAudio(ext);
    case 'documents':
      return isDoc(ext);
    case 'software':
      return isSoftware(ext);
    case 'all':
    default:
      return true;
  }
}

export function getFileCategory(filename: string): 'video' | 'audio' | 'documents' | 'software' | 'other' {
  if (isVideoName(filename)) return 'video';
  const ext = getFileExtension(filename);
  if (isVideo(ext)) return 'video';
  if (isAudio(ext)) return 'audio';
  if (isDoc(ext)) return 'documents';
  if (isSoftware(ext)) return 'software';
  return 'other';
}

export function sanitizeMagnetLink(uri: string): string {
  let clean = uri.trim();
  if (!clean.toLowerCase().startsWith('magnet:')) {
    return clean;
  }
  
  // Normalize to NFC to ensure robust matching on both Windows (NFC) and macOS/iOS (NFD) inputs
  clean = clean.normalize('NFC');
  
  // Fix Telex / typing typos in magnet:?xt=urn:btih
  clean = clean.replace(/xt[ủư]n:btih:?/i, 'xt=urn:btih:');
  clean = clean.replace(/xt=[ủư]n:btih:?/i, 'xt=urn:btih:');
  clean = clean.replace(/xt:btih:?/i, 'xt=urn:btih:');
  clean = clean.replace(/xt=btih:?/i, 'xt=urn:btih:');
  
  // Fix missing '=' in query parameters (e.g. '&dnThe' -> '&dn=The', '&trudp' -> '&tr=udp')
  clean = clean.replace(/&dn([^=])/gi, '&dn=$1');
  clean = clean.replace(/&tr([^=])/gi, '&tr=$1');
  
  // Fix Vietnamese diacritic typos in common tracker domains (e.g. 'ỏg' -> 'org')
  // Collapse any leading dots or hyphens (like '.-ỏg', '-ỏg', '.ỏg') into '.org' / '.de'
  clean = clean.replace(/[.-]+ỏg/gi, '.org');
  clean = clean.replace(/[.-]+đ/gi, '.de');
  clean = clean.replace(/lecherspẩdise/gi, 'leechersparadise');
  
  // Strip trailing junk characters (like trailing =, -, + from copy-paste)
  clean = clean.replace(/[=\-+]+$/, '');
  
  return clean;
}

export function isGoogleDriveUrl(url: string): boolean {
  if (!url) return false;
  return /drive\.google\.com|drive\.usercontent\.google\.com|docs\.google\.com/i.test(url);
}

export function extractGdriveId(url: string): string | null {
  if (!url) return null;
  const match = url.match(/\/file\/d\/([a-zA-Z0-9_-]+)/i) ||
                url.match(/[?&]id=([a-zA-Z0-9_-]+)/i) ||
                url.match(/\/document\/d\/([a-zA-Z0-9_-]+)/i) ||
                url.match(/\/open\?id=([a-zA-Z0-9_-]+)/i) ||
                url.match(/\/uc\?id=([a-zA-Z0-9_-]+)/i);
  return match ? match[1] : null;
}

export function parseDownloadUrls(input: string): string[] {
  if (!input) return [];
  const URL_REGEX = /(https?:\/\/[^\s"'<>()]+|ftp:\/\/[^\s"'<>()]+|magnet:\?[^\s"'<>()]+)/gi;
  const matches = input.match(URL_REGEX);
  if (matches && matches.length > 0) {
    const cleaned = matches.map(u => u.replace(/[,\s;]+$/, '').trim()).filter(Boolean);
    return Array.from(new Set(cleaned));
  }
  return Array.from(new Set(
    input.split(/[\r\n,;]+/).map(u => u.trim()).filter(Boolean)
  ));
}

const TV_EPISODE_RE = /(?:^|[\s._\-[(])(?:s(\d{1,2})\.?e(\d{1,3})|(\d{1,2})x(\d{2}))(?:[\s._\-\][]|$)/i;
const TV_SEASON_RE = /(?:^|[\s._\-[(])(?:season[\s._-]*(\d{1,2})|s(\d{1,2})(?=[\s._-]*(?:1080p|720p|2160p|4k|uhd|web|hdtv|bluray|bdrip|x264|x265|hevc|complete|pack|multi|$))|complete[\s._-]+series)(?:[\s._\-\][]|$)/i;

export function isTvShowName(filename: string): boolean {
  if (!filename) return false;
  return TV_EPISODE_RE.test(filename) || TV_SEASON_RE.test(filename);
}

export function getFallbackTvShowDir(title: string, baseDir = '/downloads'): string {
  const cleanBase = (baseDir || '/downloads').replace(/[/\\]+$/, '') || '/downloads';
  const raw = (title || '').trim().replace(/\.(?:mkv|mp4|avi|mov|flv|wmv|webm|ts|m4v|torrent)$/i, '');

  const epMatch = raw.match(TV_EPISODE_RE);
  const seasonMatch = epMatch ? null : raw.match(TV_SEASON_RE);
  const isEpisode = Boolean(epMatch);

  let seasonNum: number | null = null;
  let prefix = raw;
  if (epMatch && epMatch.index !== undefined) {
    seasonNum = parseInt(epMatch[1] || epMatch[3], 10);
    prefix = raw.slice(0, epMatch.index);
  } else if (seasonMatch && seasonMatch.index !== undefined) {
    const sVal = seasonMatch[1] || seasonMatch[2];
    seasonNum = sVal ? parseInt(sVal, 10) : null;
    prefix = raw.slice(0, seasonMatch.index);
  } else {
    const codecMatch = prefix.match(/[\s._\-[(](?:1080p|720p|2160p|4k|uhd|web-?dl|webrip|bluray|bdrip|hdrip|hdtv|x264|x265|hevc)/i);
    if (codecMatch && codecMatch.index !== undefined) {
      prefix = prefix.slice(0, codecMatch.index);
    }
  }

  let year: string | null = null;
  const yearMatch = prefix.match(/[\s._\-([]((?:19|20)\d{2})[\s._\-)\]]*$/);
  if (yearMatch && yearMatch.index !== undefined) {
    year = yearMatch[1];
    prefix = prefix.slice(0, yearMatch.index);
  }

  let showName = prefix
    .replace(/\[[^\]]*\]/g, ' ')
    .replace(/[._]+/g, ' ')
    .split('')
    .map((ch) => (ch.charCodeAt(0) < 32 ? ' ' : ch))
    .join('')
    .replace(/[<>:"/\\|?*]/g, ' ')
    .replace(/\s+/g, ' ')
    .replace(/^[\s.\-_]+|[\s.\-_]+$/g, '');

  if (showName && (showName === showName.toLowerCase() || showName === showName.toUpperCase())) {
    showName = showName.replace(/\b\w/g, (c) => c.toUpperCase());
  }

  if (!showName) {
    return `${cleanBase}/TV Shows`;
  }

  const showFolder = year ? `${showName} (${year})` : showName;
  if (isEpisode && seasonNum !== null && !Number.isNaN(seasonNum)) {
    const padded = String(seasonNum).padStart(2, '0');
    return `${cleanBase}/TV Shows/${showFolder}/Season ${padded}`;
  }
  return `${cleanBase}/TV Shows/${showFolder}`;
}

export async function resolveMediaDownloadDir(params: {
  title: string;
  category?: string;
  baseDir?: string;
  apiUrl: string;
  headers?: Record<string, string>;
}): Promise<string> {
  const { title, category = '', baseDir = '/downloads', apiUrl, headers } = params;
  const cleanBase = (baseDir || '/downloads').replace(/[/\\]+$/, '') || '/downloads';
  const catLower = category.trim().toLowerCase();
  const isTv = ['tv', 'tv series', 'tv shows', 'tvshows'].includes(catLower) || isTvShowName(title);
  const fallback = isTv ? getFallbackTvShowDir(title, cleanBase) : `${cleanBase}/Movies`;

  try {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 2500);
    const url = `${apiUrl}?title=${encodeURIComponent(title)}&category=${encodeURIComponent(category)}&base_dir=${encodeURIComponent(cleanBase)}`;
    const res = await apiFetch(url, { headers, signal: controller.signal });
    clearTimeout(timer);
    if (res.ok) {
      const data = await res.json();
      if (data?.dir) return data.dir;
    }
  } catch {
    // Fallback to deterministic local classification
  }
  return fallback;
}




