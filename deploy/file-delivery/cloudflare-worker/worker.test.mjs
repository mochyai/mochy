import assert from 'node:assert/strict';
import { createHash, createHmac } from 'node:crypto';
import test from 'node:test';
import { createWorker } from './worker.js';

const viewerHost = 'oss.example.com';
const upstreamHost = 's3.example.com';
const region = 'us-east-1';
const bucket = 'mochy-bucket';
const activeKey = { accessKeyId: 'active-access', secretAccessKey: 'active-secret' };
const previousKey = { accessKeyId: 'previous-access', secretAccessKey: 'previous-secret' };
const modelKey1 = '0123456789abcdef0123456789abcdef';
const modelKey2 = '00112233445566778899aabbccddeeff';

const baseEnv = {
  VIEWER_HOST: viewerHost,
  S3_ENDPOINT: 'https://' + upstreamHost,
  S3_REGION: region,
  S3_BUCKET: bucket,
  S3_ACCESS_KEY_ID: activeKey.accessKeyId,
  S3_SECRET_ACCESS_KEY: activeKey.secretAccessKey,
  S3_PREVIOUS_ACCESS_KEY_ID: previousKey.accessKeyId,
  S3_PREVIOUS_SECRET_ACCESS_KEY: previousKey.secretAccessKey,
  MODEL_READ_KEYS: JSON.stringify({ k1: modelKey1, k2: modelKey2 }),
};

function encodeRFC3986(value) {
  return encodeURIComponent(value).replace(/[!'()*]/g, c => '%' + c.charCodeAt(0).toString(16).toUpperCase());
}

function hmac(secret, value) {
  return createHmac('sha256', secret).update(value).digest();
}

function signModelToken({
  ver = 'v1',
  kid = 'k1',
  secret = modelKey1,
  host = viewerHost,
  bucketName = bucket,
  objKey = 'u/owner-1/o/0123456789abcdef0123456789',
  contentType = 'image/png',
  contentDisposition = 'attachment; filename="shot.png"',
} = {}) {
  const payload = [ver, kid, host, bucketName, objKey, contentType, contentDisposition].join('\x00');
  const bodyB64 = Buffer.from(payload, 'utf8').toString('base64url');
  const sigB64 = createHmac('sha256', Buffer.from(secret, 'utf8'))
    .update('mochy-edge-model-v1\x00' + bodyB64, 'utf8')
    .digest('base64url');
  return bodyB64 + '.' + sigB64;
}

function buildPresignedUrl(method, path, { extraHeaders = {}, extraQuery = {}, cred = activeKey, now = new Date() } = {}) {
  const date = now.toISOString().replace(/[:-]|\.\d{3}/g, '');
  const scope = date.slice(0, 8) + '/' + region + '/s3/aws4_request';
  const headers = { host: viewerHost, ...extraHeaders };
  const names = Object.keys(headers).sort();
  const signedHeaders = names.join(';');
  const query = new URLSearchParams({
    'X-Amz-Algorithm': 'AWS4-HMAC-SHA256',
    'X-Amz-Credential': cred.accessKeyId + '/' + scope,
    'X-Amz-Date': date,
    'X-Amz-Expires': '300',
    'X-Amz-SignedHeaders': signedHeaders,
    ...extraQuery,
  });
  const params = Array.from(query, ([k, v]) => encodeRFC3986(k) + '=' + encodeRFC3986(v)).sort().join('&');
  const canonical = [
    method, path, params,
    names.map(name => name + ':' + headers[name] + '\n').join(''),
    signedHeaders, 'UNSIGNED-PAYLOAD',
  ].join('\n');
  const signingKey = ['AWS4' + cred.secretAccessKey, date.slice(0, 8), region, 's3', 'aws4_request'].reduce(hmac);
  const stringToSign = [
    'AWS4-HMAC-SHA256', date, scope,
    createHash('sha256').update(canonical).digest('hex'),
  ].join('\n');
  query.set('X-Amz-Signature', hmac(signingKey, stringToSign).toString('hex'));
  return 'https://' + viewerHost + path + '?' + query.toString();
}

function verifyUpstreamSigV4(method, upstreamUrlStr, reqHeaders, cred = activeKey) {
  const u = new URL(upstreamUrlStr);
  const query = new URLSearchParams(u.search);
  const signature = query.get('X-Amz-Signature');
  query.delete('X-Amz-Signature');
  const names = query.get('X-Amz-SignedHeaders').split(';');
  const headers = Object.fromEntries(names.map(name => [
    name,
    name === 'host' ? u.host : reqHeaders.get(name),
  ]));
  const params = Array.from(query, ([k, v]) => encodeRFC3986(k) + '=' + encodeRFC3986(v)).sort().join('&');
  const canonical = [
    method, u.pathname, params,
    names.map(name => name + ':' + headers[name] + '\n').join(''),
    names.join(';'), 'UNSIGNED-PAYLOAD',
  ].join('\n');
  const date = query.get('X-Amz-Date');
  const scope = date.slice(0, 8) + '/' + region + '/s3/aws4_request';
  const signingKey = ['AWS4' + cred.secretAccessKey, date.slice(0, 8), region, 's3', 'aws4_request'].reduce(hmac);
  const stringToSign = [
    'AWS4-HMAC-SHA256', date, scope,
    createHash('sha256').update(canonical).digest('hex'),
  ].join('\n');
  return signature === hmac(signingKey, stringToSign).toString('hex');
}

function mockFetch(recorder, status = 200, body = 'ok') {
  return async (url, init) => {
    recorder.push({ url, init });
    return new Response(init.method === 'HEAD' ? null : body, {
      status,
      headers: { 'Content-Type': 'image/png' },
    });
  };
}

test('L3-B /model verifies Cross-Language Golden Vector and re-signs 60s GET/HEAD/Range with sandbox headers', async () => {
  const goldenToken =
    'djEAazEAb3NzLmV4YW1wbGUuY29tAG1vY2h5LWJ1Y2tldAB1L293bmVyLTEvby8wMTIzNDU2Nzg5YWJjZGVmMDEyMzQ1Njc4OQBpbWFnZS9wbmcAYXR0YWNobWVudDsgZmlsZW5hbWU9InNob3QucG5nIg' +
    '.-7HJv1ejMFopY7TUnh2G4hrqwvncOIh_JoqdpnqwIKM';
  assert.equal(signModelToken(), goldenToken);

  for (const method of ['GET', 'HEAD']) {
    const calls = [];
    const worker = createWorker(mockFetch(calls, 200, 'png-bytes'));
    const req = new Request('https://' + viewerHost + '/model?token=' + goldenToken, {
      method,
      headers: {
        Range: 'bytes=0-15',
        Cookie: 'session=secret',
        Authorization: 'Bearer secret',
      },
    });
    const res = await worker(req, baseEnv);
    assert.equal(res.status, 200);
    assert.equal(res.headers.get('content-security-policy'), 'sandbox');
    assert.equal(res.headers.get('x-content-type-options'), 'nosniff');
    assert.equal(res.headers.get('referrer-policy'), 'no-referrer');
    assert.equal(res.headers.get('cache-control'), 'private, no-store');
    assert.equal(res.headers.get('access-control-allow-origin'), '*');

    assert.equal(calls.length, 1);
    const { url, init } = calls[0];
    const upstream = new URL(url);
    assert.equal(upstream.host, upstreamHost);
    assert.equal(upstream.pathname, '/mochy-bucket/u/owner-1/o/0123456789abcdef0123456789');
    assert.equal(upstream.searchParams.get('X-Amz-Expires'), '60');
    assert.equal(upstream.searchParams.get('response-content-type'), 'image/png');
    assert.equal(upstream.searchParams.get('response-content-disposition'), 'attachment; filename="shot.png"');
    assert.equal(init.method, method);
    assert.equal(init.headers.get('range'), 'bytes=0-15');
    assert.equal(init.headers.get('cookie'), null);
    assert.equal(init.headers.get('authorization'), null);
    assert.equal(verifyUpstreamSigV4(method, url, init.headers, activeKey), true);
  }
});

test('L3-B /model supports dual-kid rotation and keyPrefix with path-style upstream', async () => {
  const calls = [];
  const worker = createWorker(mockFetch(calls));
  const tok2 = signModelToken({
    kid: 'k2',
    secret: modelKey2,
    objKey: 'prod/u/owner-1/o/img_1',
    contentType: 'image/webp',
    contentDisposition: 'attachment',
  });
  const res = await worker(
    new Request('https://' + viewerHost + '/model?token=' + tok2, { method: 'GET' }),
    { ...baseEnv, S3_KEY_PREFIX: 'prod/' }
  );
  assert.equal(res.status, 200);
  const upstream = new URL(calls[0].url);
  assert.equal(upstream.host, upstreamHost);
  assert.equal(upstream.pathname, '/' + bucket + '/prod/u/owner-1/o/img_1');
  assert.equal(verifyUpstreamSigV4('GET', calls[0].url, calls[0].init.headers, activeKey), true);
});

test('L3-B /model rejects injection, NamedKey, traversal, wrong host/bucket, bad methods, and missing keys', async () => {
  const calls = [];
  const worker = createWorker(mockFetch(calls));
  const validTok = signModelToken();

  assert.equal((await worker(new Request('https://' + viewerHost + '/model', { method: 'OPTIONS' }), baseEnv)).status, 204);
  assert.equal((await worker(new Request('https://' + viewerHost + '/model?token=' + validTok, { method: 'PUT' }), baseEnv)).status, 405);
  assert.equal((await worker(new Request('https://' + viewerHost + '/model'), baseEnv)).status, 403);
  assert.equal((await worker(new Request('https://' + viewerHost + '/model?token=' + validTok + '&X-Amz-Expires=999'), baseEnv)).status, 403);
  assert.equal((await worker(new Request('https://' + viewerHost + '/model?token=' + validTok + '&response-content-type=text/html'), baseEnv)).status, 403);
  assert.equal((await worker(new Request('https://' + viewerHost + '/model?token=' + validTok + '&token=' + validTok), baseEnv)).status, 403);

  for (const badTok of [
    signModelToken({ host: 'other.example.com' }),
    signModelToken({ bucketName: 'other-bucket' }),
    signModelToken({ objKey: 'u/owner-1/docs/report.pdf' }),
    signModelToken({ objKey: 'u/owner-1/files/f_99' }),
    signModelToken({ objKey: 'u/owner-1/images/uploaded/pic_1.webp' }),
    signModelToken({ objKey: 'u/owner-1/o/extra/nested' }),
    signModelToken({ objKey: 'u/owner-1/o/../escape' }),
    signModelToken({ objKey: 'u/owner-1/o/a\\b' }),
    signModelToken({ objKey: '/u/owner-1/o/abc' }),
    signModelToken({ contentType: 'text/html' }),
    signModelToken({ contentDisposition: 'inline' }),
    signModelToken({ kid: 'k9' }),
    signModelToken({ secret: 'ffffffffffffffffffffffffffffffff' }),
  ]) {
    const res = await worker(new Request('https://' + viewerHost + '/model?token=' + badTok), baseEnv);
    assert.equal(res.status, 403);
    assert.equal(res.headers.get('content-security-policy'), 'sandbox');
  }

  // Missing MODEL_READ_KEYS fails /model with 403 while keeping Stage 1 working
  const noModelEnv = { ...baseEnv, MODEL_READ_KEYS: '' };
  assert.equal((await worker(new Request('https://' + viewerHost + '/model?token=' + validTok), noModelEnv)).status, 403);

  // Malformed MODEL_READ_KEYS fails closed with 503
  assert.equal((await worker(new Request('https://' + viewerHost + '/model?token=' + validTok), { ...baseEnv, MODEL_READ_KEYS: '{"k1":"short"}' })).status, 503);
  assert.equal(calls.length, 0);
});

test('/<bucket>/* presigned GET and PUT verify dual-key SigV4 and re-sign upstream with security headers', async () => {
  const calls = [];
  const worker = createWorker(mockFetch(calls, 200, 'file-body'));

  const getUrl = buildPresignedUrl('GET', '/' + bucket + '/u/owner-1/o/obj1', { cred: activeKey });
  const getRes = await worker(new Request(getUrl, { method: 'GET', headers: { Range: 'bytes=0-3', Cookie: 'drop' } }), baseEnv);
  assert.equal(getRes.status, 200);
  assert.equal(getRes.headers.get('content-security-policy'), 'sandbox');
  assert.equal(getRes.headers.get('x-content-type-options'), 'nosniff');
  assert.equal(calls[0].init.headers.get('range'), 'bytes=0-3');
  assert.equal(calls[0].init.headers.get('cookie'), null);
  assert.equal(verifyUpstreamSigV4('GET', calls[0].url, calls[0].init.headers, activeKey), true);

  const putUrl = buildPresignedUrl('PUT', '/' + bucket + '/u/owner-1/o/obj2', {
    extraHeaders: { 'content-type': 'image/png' },
    cred: previousKey,
  });
  const putRes = await worker(new Request(putUrl, { method: 'PUT', headers: { 'content-type': 'image/png' }, body: 'raw' }), baseEnv);
  assert.equal(putRes.status, 200);
  assert.equal(verifyUpstreamSigV4('PUT', calls[1].url, calls[1].init.headers, previousKey), true);
  assert.equal(verifyUpstreamSigV4('PUT', calls[1].url, calls[1].init.headers, activeKey), false);

  // OPTIONS preflight and unknown paths
  assert.equal((await worker(new Request('https://' + viewerHost + '/' + bucket + '/x', { method: 'OPTIONS' }), baseEnv)).status, 204);
  assert.equal((await worker(new Request('https://' + viewerHost + '/'), baseEnv)).status, 404);
  assert.equal((await worker(new Request('https://' + viewerHost + '/' + bucket + '/'), baseEnv)).status, 404);
});

test('upstream subrequests explicitly disable edge caching with cache: no-store', async () => {
  const calls = [];
  const worker = createWorker(mockFetch(calls, 200, 'ok'));
  const tok = signModelToken();

  await worker(new Request('https://' + viewerHost + '/model?token=' + tok, { method: 'GET' }), baseEnv);
  await worker(new Request('https://' + viewerHost + '/model?token=' + tok, { method: 'HEAD' }), baseEnv);
  await worker(new Request(buildPresignedUrl('GET', '/' + bucket + '/u/owner-1/o/obj3'), { method: 'GET' }), baseEnv);
  await worker(new Request(buildPresignedUrl('HEAD', '/' + bucket + '/u/owner-1/o/obj3'), { method: 'HEAD' }), baseEnv);
  await worker(new Request(buildPresignedUrl('PUT', '/' + bucket + '/u/owner-1/o/obj4', {
    extraHeaders: { 'content-type': 'image/png' },
  }), { method: 'PUT', headers: { 'content-type': 'image/png' }, body: 'raw' }), baseEnv);

  assert.equal(calls.length, 5);
  for (const call of calls) {
    assert.equal(call.init.cache, 'no-store');
  }
});
