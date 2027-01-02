// Stateless Cloudflare Worker for Mochy file delivery:
// - /<bucket>/* : Stage 1 / L2+L3 presigned GET/HEAD/PUT SigV4 verify + upstream re-sign
// - /model      : Stage 2 L3-B EdgeHMAC verify + 60s upstream SigV4 re-sign (GET/HEAD)

const encoder = new TextEncoder();
const utf8Decoder = new TextDecoder('utf-8', { fatal: true });

const allowedPresignQuery = new Set([
  'X-Amz-Algorithm', 'X-Amz-Credential', 'X-Amz-Date', 'X-Amz-Expires',
  'X-Amz-SignedHeaders', 'X-Amz-Signature', 'X-Amz-Checksum-Mode', 'x-id',
  'response-content-disposition', 'response-content-type',
]);
const putHeaders = new Set([
  'content-type;host',
  'content-type;host;x-amz-checksum-sha256;x-amz-meta-sha256',
  'content-length;content-type;host;x-amz-checksum-sha256;x-amz-meta-sha256',
]);
const passthroughReadHeaders = [
  'accept-encoding', 'if-modified-since', 'if-none-match',
  'if-range', 'if-unmodified-since', 'range',
];
const kidPattern = /^[A-Za-z0-9._-]{1,64}$/;
const b64urlPattern = /^[A-Za-z0-9_-]+$/;
const immutableKeyPattern = /^u\/[^/]+\/o\/[A-Za-z0-9_-]+$/;
const safeContentTypes = new Set([
  'image/png', 'image/jpeg', 'image/webp', 'image/gif',
  'application/pdf', 'text/plain', 'application/octet-stream',
]);
const safeMediaTypePattern = /^(?:audio|video)\/[a-z0-9][a-z0-9.+-]{0,63}$/;
const safeDispositionPattern = /^attachment(?:; filename="[A-Za-z0-9._-]+")?$/;

function encodeRFC3986(value) {
  return encodeURIComponent(value).replace(/[!'()*]/g, c => '%' + c.charCodeAt(0).toString(16).toUpperCase());
}

function encodeBase64Url(bytes) {
  let bin = '';
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function decodeBase64Url(str) {
  if (!b64urlPattern.test(str) || str.length % 4 === 1) return null;
  const padded = str.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - (str.length % 4)) % 4);
  let bin;
  try {
    bin = atob(padded);
  } catch {
    return null;
  }
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  if (encodeBase64Url(bytes) !== str) return null;
  return bytes;
}

function toHex(bytes) {
  let out = '';
  for (let i = 0; i < bytes.length; i++) out += bytes[i].toString(16).padStart(2, '0');
  return out;
}

function hexToBytes(hex) {
  if (typeof hex !== 'string' || hex.length % 2 !== 0 || !/^[a-f0-9]+$/.test(hex)) return null;
  const out = new Uint8Array(hex.length / 2);
  for (let i = 0; i < out.length; i++) out[i] = parseInt(hex.slice(i * 2, i * 2 + 2), 16);
  return out;
}

function constantTimeEqual(a, b) {
  if (!a || !b || a.length !== b.length) return false;
  let diff = 0;
  for (let i = 0; i < a.length; i++) diff |= a[i] ^ b[i];
  return diff === 0;
}

async function sha256Hex(value) {
  const data = typeof value === 'string' ? encoder.encode(value) : value;
  const digest = await crypto.subtle.digest('SHA-256', data);
  return toHex(new Uint8Array(digest));
}

async function hmacSha256(keyBytes, message) {
  const rawKey = typeof keyBytes === 'string' ? encoder.encode(keyBytes) : keyBytes;
  const cryptoKey = await crypto.subtle.importKey('raw', rawKey, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
  const msgBytes = typeof message === 'string' ? encoder.encode(message) : message;
  const sig = await crypto.subtle.sign('HMAC', cryptoKey, msgBytes);
  return new Uint8Array(sig);
}

async function deriveSigningKey(secretAccessKey, shortDate, region) {
  let k = encoder.encode('AWS4' + secretAccessKey);
  for (const part of [shortDate, region, 's3', 'aws4_request']) {
    k = await hmacSha256(k, part);
  }
  return k;
}

async function signSigV4(method, canonicalUri, query, headers, signingKey, date, scope) {
  const names = Object.keys(headers).sort();
  const signed = names.join(';');
  query.set('X-Amz-SignedHeaders', signed);
  const params = Array.from(query, ([k, v]) => encodeRFC3986(k) + '=' + encodeRFC3986(v)).sort().join('&');
  const canonical = [
    method, canonicalUri, params,
    names.map(k => k + ':' + headers[k] + '\n').join(''), signed, 'UNSIGNED-PAYLOAD',
  ].join('\n');
  const hash = await sha256Hex(canonical);
  const signature = await hmacSha256(signingKey, ['AWS4-HMAC-SHA256', date, scope, hash].join('\n'));
  return { params, signature };
}

function isValidImmutableKey(objKey, keyPrefix) {
  if (typeof objKey !== 'string' || !objKey || objKey.length > 512) return false;
  if (objKey.includes('..') || objKey.includes('\\') || /[\x00-\x1f\x7f]/.test(objKey)) return false;
  const segments = objKey.split('/');
  if (segments.some(seg => !seg || seg === '.')) return false;
  let rel = objKey;
  if (keyPrefix) {
    if (!rel.startsWith(keyPrefix + '/')) return false;
    rel = rel.slice(keyPrefix.length + 1);
  }
  return immutableKeyPattern.test(rel);
}

function isSafeContentType(contentType) {
  return typeof contentType === 'string' &&
    (safeContentTypes.has(contentType) || safeMediaTypePattern.test(contentType));
}

function isSafeContentDisposition(disposition) {
  return typeof disposition === 'string' && safeDispositionPattern.test(disposition);
}

function parseConfig(env) {
  if (!env || typeof env !== 'object') return null;
  const bucket = typeof env.S3_BUCKET === 'string' ? env.S3_BUCKET.trim() : '';
  const region = typeof env.S3_REGION === 'string' ? env.S3_REGION.trim() : '';
  const viewerHost = typeof env.VIEWER_HOST === 'string' ? env.VIEWER_HOST.trim().toLowerCase() : '';
  const rawEndpoint = typeof env.S3_ENDPOINT === 'string' ? env.S3_ENDPOINT.trim() : '';
  if (!bucket || bucket.includes('/') || !region || !viewerHost || !rawEndpoint) return null;

  let endpointUrl;
  try {
    endpointUrl = new URL(rawEndpoint.includes('://') ? rawEndpoint : 'https://' + rawEndpoint);
  } catch {
    return null;
  }
  if (endpointUrl.protocol !== 'https:' || endpointUrl.username || endpointUrl.password ||
      endpointUrl.search || endpointUrl.hash) return null;

  const accessKeyId = typeof env.S3_ACCESS_KEY_ID === 'string' ? env.S3_ACCESS_KEY_ID : '';
  const secretAccessKey = typeof env.S3_SECRET_ACCESS_KEY === 'string' ? env.S3_SECRET_ACCESS_KEY : '';
  if (!accessKeyId || !secretAccessKey) return null;

  const candidates = [{ accessKeyId, secretAccessKey }];
  const prevId = typeof env.S3_PREVIOUS_ACCESS_KEY_ID === 'string' ? env.S3_PREVIOUS_ACCESS_KEY_ID : '';
  const prevSecret = typeof env.S3_PREVIOUS_SECRET_ACCESS_KEY === 'string' ? env.S3_PREVIOUS_SECRET_ACCESS_KEY : '';
  if (prevId || prevSecret) {
    if (!prevId || !prevSecret) return null;
    candidates.push({ accessKeyId: prevId, secretAccessKey: prevSecret });
  }

  const modelReadKeys = Object.create(null);
  if (env.MODEL_READ_KEYS !== undefined && env.MODEL_READ_KEYS !== null && env.MODEL_READ_KEYS !== '') {
    let parsed;
    if (typeof env.MODEL_READ_KEYS === 'string') {
      try {
        parsed = JSON.parse(env.MODEL_READ_KEYS);
      } catch {
        return null;
      }
    } else if (typeof env.MODEL_READ_KEYS === 'object' && !Array.isArray(env.MODEL_READ_KEYS)) {
      parsed = env.MODEL_READ_KEYS;
    } else {
      return null;
    }
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null;
    for (const [kid, secret] of Object.entries(parsed)) {
      if (!kidPattern.test(kid)) return null;
      if (typeof secret !== 'string' || encoder.encode(secret.trim()).length < 32) return null;
      modelReadKeys[kid] = secret;
    }
  }

  const keyPrefix = typeof env.S3_KEY_PREFIX === 'string'
    ? env.S3_KEY_PREFIX.trim().replace(/^\/+|\/+$/g, '')
    : '';
  const upstreamHost = endpointUrl.host;

  return {
    bucket,
    region,
    viewerHost,
    upstreamHost,
    keyPrefix,
    candidates,
    modelReadKeys,
  };
}

function applySecurityHeaders(headers) {
  headers.set('Access-Control-Allow-Origin', '*');
  headers.set('Access-Control-Expose-Headers', '*');
  headers.set('Cache-Control', 'private, no-store');
  headers.set('Referrer-Policy', 'no-referrer');
  headers.set('Content-Security-Policy', 'sandbox');
  headers.set('X-Content-Type-Options', 'nosniff');
  return headers;
}

function errorResponse(status, extra = {}) {
  const headers = applySecurityHeaders(new Headers(extra));
  headers.set('Cache-Control', 'no-store');
  return new Response(null, { status, headers });
}

function preflightResponse(methods, allowHeaders) {
  return new Response(null, {
    status: 204,
    headers: {
      'Access-Control-Allow-Origin': '*',
      'Access-Control-Allow-Methods': methods,
      'Access-Control-Allow-Headers': allowHeaders,
      'Access-Control-Max-Age': '600',
      'Cache-Control': 'no-store',
    },
  });
}

function proxyResponse(upstream) {
  const headers = applySecurityHeaders(new Headers(upstream.headers));
  return new Response(upstream.body, {
    status: upstream.status,
    statusText: upstream.statusText,
    headers,
  });
}

async function handleModelRequest(request, url, cfg, fetchImpl) {
  if (request.method === 'OPTIONS') {
    return preflightResponse('GET, HEAD, OPTIONS', 'Range, If-Range, If-None-Match, If-Modified-Since');
  }
  if (request.method !== 'GET' && request.method !== 'HEAD') {
    return errorResponse(405, { Allow: 'GET, HEAD, OPTIONS' });
  }

  const reqHost = (request.headers.get('host') || url.host).toLowerCase();
  if (reqHost !== cfg.viewerHost) return errorResponse(503);

  const q = url.searchParams;
  const queryKeys = Array.from(q.keys());
  if (queryKeys.length !== 1 || queryKeys[0] !== 'token' || q.getAll('token').length !== 1) {
    return errorResponse(403);
  }

  const token = q.get('token') || '';
  const dot = token.indexOf('.');
  if (dot <= 0 || dot !== token.lastIndexOf('.') || dot === token.length - 1) return errorResponse(403);
  const bodyB64 = token.slice(0, dot);
  const sigB64 = token.slice(dot + 1);
  const bodyBytes = decodeBase64Url(bodyB64);
  const sigBytes = decodeBase64Url(sigB64);
  if (!bodyBytes || !sigBytes || sigBytes.length !== 32) return errorResponse(403);

  let bodyText;
  try {
    bodyText = utf8Decoder.decode(bodyBytes);
  } catch {
    return errorResponse(403);
  }
  const fields = bodyText.split('\x00');
  if (fields.length !== 7) return errorResponse(403);
  const [ver, kid, tokenHost, tokenBucket, objKey, contentType, contentDisposition] = fields;
  if (ver !== 'v1' || !kidPattern.test(kid) || tokenHost !== cfg.viewerHost ||
      tokenBucket !== cfg.bucket || !isValidImmutableKey(objKey, cfg.keyPrefix) ||
      !isSafeContentType(contentType) || !isSafeContentDisposition(contentDisposition)) {
    return errorResponse(403);
  }

  const secret = cfg.modelReadKeys[kid];
  if (!secret) return errorResponse(403);
  const expectedSig = await hmacSha256(secret, 'mochy-edge-model-v1\x00' + bodyB64);
  if (!constantTimeEqual(expectedSig, sigBytes)) return errorResponse(403);

  const encodedKey = objKey.split('/').map(encodeRFC3986).join('/');
  const upstreamPath = '/' + encodeRFC3986(cfg.bucket) + '/' + encodedKey;

  const activeKey = cfg.candidates[0];
  const date = new Date().toISOString().replace(/[:-]|\.\d{3}/g, '');
  const scope = [date.slice(0, 8), cfg.region, 's3', 'aws4_request'].join('/');
  const signingKey = await deriveSigningKey(activeKey.secretAccessKey, date.slice(0, 8), cfg.region);
  const upstreamQuery = new URLSearchParams({
    'X-Amz-Algorithm': 'AWS4-HMAC-SHA256',
    'X-Amz-Credential': activeKey.accessKeyId + '/' + scope,
    'X-Amz-Date': date,
    'X-Amz-Expires': '60',
    'response-content-type': contentType,
    'response-content-disposition': contentDisposition,
  });
  const upstreamSig = await signSigV4(
    request.method, upstreamPath, upstreamQuery,
    { host: cfg.upstreamHost }, signingKey, date, scope
  );
  const upstreamUrl = 'https://' + cfg.upstreamHost + upstreamPath + '?' +
    upstreamSig.params + '&X-Amz-Signature=' + toHex(upstreamSig.signature);

  const fwdHeaders = new Headers();
  for (const name of passthroughReadHeaders) {
    const val = request.headers.get(name);
    if (val !== null) fwdHeaders.set(name, val);
  }
  const upstreamRes = await fetchImpl(upstreamUrl, {
    method: request.method,
    headers: fwdHeaders,
    redirect: 'manual',
    cache: 'no-store',
  });
  return proxyResponse(upstreamRes);
}

async function handlePresignedRequest(request, url, cfg, fetchImpl) {
  if (request.method === 'OPTIONS') {
    return preflightResponse(
      'GET, HEAD, PUT, OPTIONS',
      'Content-Type, Content-Length, x-amz-checksum-sha256, x-amz-meta-sha256, Range, If-Range, If-None-Match, If-Modified-Since'
    );
  }
  if (!['GET', 'HEAD', 'PUT'].includes(request.method)) {
    return errorResponse(405, { Allow: 'GET, HEAD, PUT, OPTIONS' });
  }

  const reqHost = (request.headers.get('host') || url.host).toLowerCase();
  if (reqHost !== cfg.viewerHost) return errorResponse(503);

  const q = new URLSearchParams(url.search);
  for (const name of q.keys()) {
    if (!allowedPresignQuery.has(name) || q.getAll(name).length !== 1) return errorResponse(403);
  }
  const sigHex = q.get('X-Amz-Signature') || '';
  q.delete('X-Amz-Signature');
  const sigBytes = hexToBytes(sigHex);
  const date = q.get('X-Amz-Date') || '';
  const ttl = q.get('X-Amz-Expires') || '';
  if (q.get('X-Amz-Algorithm') !== 'AWS4-HMAC-SHA256' || !sigBytes || sigBytes.length !== 32 ||
      !/^\d{8}T\d{6}Z$/.test(date) || !/^[1-9]\d{0,5}$/.test(ttl) ||
      +ttl > (request.method === 'PUT' ? 900 : 604800)) {
    return errorResponse(403);
  }
  const start = Date.parse(date.replace(/(....)(..)(..)T(..)(..)(..)Z/, '$1-$2-$3T$4:$5:$6Z'));
  const age = Date.now() - start;
  if (!Number.isFinite(age) || age < -60000 || age >= +ttl * 1000) return errorResponse(403);

  const names = q.get('X-Amz-SignedHeaders');
  if (request.method === 'PUT' ? !putHeaders.has(names) : names !== 'host') return errorResponse(403);
  const signed = {};
  for (const name of names.split(';')) {
    if (name === 'host') {
      signed.host = cfg.viewerHost;
      continue;
    }
    const val = request.headers.get(name);
    if (val === null) return errorResponse(403);
    signed[name] = val.trim().replace(/[ \t]+/g, ' ');
  }

  const scope = [date.slice(0, 8), cfg.region, 's3', 'aws4_request'].join('/');
  const credential = q.get('X-Amz-Credential');
  const matchedKey = cfg.candidates.find(entry => credential === entry.accessKeyId + '/' + scope);
  if (!matchedKey) return errorResponse(403);

  const signingKey = await deriveSigningKey(matchedKey.secretAccessKey, date.slice(0, 8), cfg.region);
  const viewer = await signSigV4(request.method, url.pathname, q, signed, signingKey, date, scope);
  if (!constantTimeEqual(viewer.signature, sigBytes)) return errorResponse(403);

  const upstreamPath = url.pathname;
  const upstreamSigned = { ...signed, host: cfg.upstreamHost };
  const upstreamSig = await signSigV4(request.method, upstreamPath, q, upstreamSigned, signingKey, date, scope);
  const upstreamUrl = 'https://' + cfg.upstreamHost + upstreamPath + '?' +
    upstreamSig.params + '&X-Amz-Signature=' + toHex(upstreamSig.signature);

  const fwdHeaders = new Headers();
  for (const name of passthroughReadHeaders) {
    const val = request.headers.get(name);
    if (val !== null) fwdHeaders.set(name, val);
  }
  for (const name of Object.keys(signed)) {
    if (name !== 'host') fwdHeaders.set(name, signed[name]);
  }
  const init = {
    method: request.method,
    headers: fwdHeaders,
    redirect: 'manual',
    cache: 'no-store',
  };
  if (request.method === 'PUT') {
    init.body = request.body;
  }
  const upstreamRes = await fetchImpl(upstreamUrl, init);
  return proxyResponse(upstreamRes);
}

export function createWorker(fetchImpl = globalThis.fetch) {
  return async function fetch(request, env) {
    const cfg = parseConfig(env);
    if (!cfg) return errorResponse(503);

    const url = new URL(request.url);
    if (url.pathname === '/model') {
      return handleModelRequest(request, url, cfg, fetchImpl);
    }
    const bucketPrefix = '/' + cfg.bucket + '/';
    if (url.pathname.startsWith(bucketPrefix) && url.pathname !== bucketPrefix) {
      return handlePresignedRequest(request, url, cfg, fetchImpl);
    }
    return errorResponse(404);
  };
}

export default {
  fetch: createWorker(),
};
