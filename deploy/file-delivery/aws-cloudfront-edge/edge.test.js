'use strict';

const assert = require('node:assert/strict');
const { execFileSync } = require('node:child_process');
const { createHash, createHmac } = require('node:crypto');
const { mkdtempSync, readFileSync, rmSync } = require('node:fs');
const { tmpdir } = require('node:os');
const { join } = require('node:path');
const { runInNewContext } = require('node:vm');
const test = require('node:test');
const { createHandler } = require('./index');
const template = require('./template');
const { renderHandler } = template;

const secretArn = 'arn:aws:secretsmanager:us-east-1:123456789012:secret:mochy/s3-edge-AbCdEf';
const certificateArn = 'arn:aws:acm:us-east-1:123456789012:certificate/01234567-89ab-cdef-0123-456789abcdef';
const secretVersionId = 'secret-version-example';

const viewerHost = 'oss.example.com';
const s3Endpoint = 's3.us-east-1.example.net';
const region = 'us-east-1';
const bucket = 'mochy-bucket';
const codeS3Bucket = 'mochy-edge-artifacts-us-east-1';
const codeS3Key = 'lambda-edge/handler.zip';
const activeKey = { accessKeyId: 'active-access', secretAccessKey: 'active-secret' };
const previousKey = { accessKeyId: 'previous-access', secretAccessKey: 'previous-secret' };
const modelKey1 = '0123456789abcdef0123456789abcdef';
const modelKey2 = '00112233445566778899aabbccddeeff';

const rendered = template({
  secretArn,
  certificateArn,
  secretVersionId,
  domain: viewerHost,
  bucket,
  region,
  s3Endpoint,
  codeS3Bucket,
  codeS3Key,
});
const viewerHandler = runInNewContext(rendered.Resources.Guard.Properties.FunctionCode + '\nhandler');

function encode(value) {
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

function modelRequestFor(method, token, { host = viewerHost, originDomain = s3Endpoint, extraQuery = '', extraHeaders = {} } = {}) {
  const qs = token === null ? extraQuery : ('token=' + token + (extraQuery ? '&' + extraQuery : ''));
  const headers = { host, ...extraHeaders };
  return {
    method,
    uri: '/model',
    querystring: qs,
    headers: Object.fromEntries(Object.entries(headers).map(([name, value]) => [
      name, [{ key: name, value }],
    ])),
    origin: { custom: { domainName: originDomain } },
  };
}

function presignedRequestFor(method, { uri = '/' + bucket + '/u/owner-1/o/abc', extraHeaders = {}, cred = activeKey, originDomain = s3Endpoint } = {}) {
  const date = new Date().toISOString().replace(/[:-]|\.\d{3}/g, '');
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
  });
  const params = Array.from(query, ([k, v]) => encode(k) + '=' + encode(v)).sort().join('&');
  const canonical = [
    method, uri, params,
    names.map(name => name + ':' + headers[name] + '\n').join(''),
    signedHeaders, 'UNSIGNED-PAYLOAD',
  ].join('\n');
  const signingKey = ['AWS4' + cred.secretAccessKey, date.slice(0, 8), region, 's3', 'aws4_request'].reduce(hmac);
  const stringToSign = [
    'AWS4-HMAC-SHA256', date, scope,
    createHash('sha256').update(canonical).digest('hex'),
  ].join('\n');
  query.set('X-Amz-Signature', hmac(signingKey, stringToSign).toString('hex'));
  return {
    method,
    uri,
    querystring: query.toString(),
    headers: Object.fromEntries(Object.entries(headers).map(([name, value]) => [
      name, [{ key: name, value }],
    ])),
    origin: { custom: { domainName: originDomain } },
  };
}

function cfEvent(request, distributionDomainName = viewerHost) {
  return { Records: [{ cf: {
    config: { requestId: 'edge-test-id', distributionDomainName },
    request,
  } }] };
}

function hasValidOriginSignature(request, cfRequestId, cred = activeKey) {
  const query = new URLSearchParams(request.querystring);
  const signature = query.get('X-Amz-Signature');
  query.delete('X-Amz-Signature');
  const names = query.get('X-Amz-SignedHeaders').split(';');
  const headers = Object.fromEntries(names.map(name => [
    name,
    name === 'x-amz-cf-id' ? cfRequestId : request.headers[name][0].value,
  ]));
  const params = Array.from(query, ([k, v]) => encode(k) + '=' + encode(v)).sort().join('&');
  const canonical = [
    request.method, request.uri, params,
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

test('L3-B /model verifies Cross-Language Golden Vector and re-signs 60s GET/HEAD/Range', async () => {
  const goldenToken =
    'djEAazEAb3NzLmV4YW1wbGUuY29tAG1vY2h5LWJ1Y2tldAB1L293bmVyLTEvby8wMTIzNDU2Nzg5YWJjZGVmMDEyMzQ1Njc4OQBpbWFnZS9wbmcAYXR0YWNobWVudDsgZmlsZW5hbWU9InNob3QucG5nIg' +
    '.-7HJv1ejMFopY7TUnh2G4hrqwvncOIh_JoqdpnqwIKM';
  assert.equal(signModelToken(), goldenToken);

  const secret = { active: activeKey, previous: previousKey, modelReadKeys: { k1: modelKey1, k2: modelKey2 } };
  const handler = createHandler({ bucket, region, s3Endpoint, viewerHost }, async () => secret);

  for (const method of ['GET', 'HEAD']) {
    const req = modelRequestFor(method, goldenToken, {
      host: method === 'HEAD' ? viewerHost.toUpperCase() : viewerHost,
      extraHeaders: { range: 'bytes=0-15', origin: 'https://chat.example.com' },
    });
    const res = await handler(cfEvent(req));
    assert.equal(res.method, method);
    assert.equal(res.uri, '/mochy-bucket/u/owner-1/o/0123456789abcdef0123456789');
    assert.equal(res.headers.host[0].value, s3Endpoint);
    assert.equal(res.headers.range[0].value, 'bytes=0-15');
    assert.equal(res.headers.origin, undefined);
    const q = new URLSearchParams(res.querystring);
    assert.equal(q.get('X-Amz-Expires'), '60');
    assert.equal(q.get('response-content-type'), 'image/png');
    assert.equal(q.get('response-content-disposition'), 'attachment; filename="shot.png"');
    assert.equal(q.get('X-Amz-SignedHeaders'), 'host;x-amz-cf-id');
    assert.equal(hasValidOriginSignature(res, 'edge-test-id', activeKey), true);
  }
});

test('supports dual-kid rotation, keyPrefix, and Stage 1 dual-key path-style presign', async () => {
  const secret = { active: activeKey, previous: previousKey, modelReadKeys: { k1: modelKey1, k2: modelKey2 } };
  const prefixedHandler = createHandler({
    bucket,
    region,
    s3Endpoint: 'https://' + s3Endpoint,
    viewerHost,
    keyPrefix: 'prod/',
  }, async () => secret);

  const tok2 = signModelToken({ kid: 'k2', secret: modelKey2, objKey: 'prod/u/owner-1/o/id42' });
  const res = await prefixedHandler(cfEvent(modelRequestFor('GET', tok2)));
  assert.equal(res.uri, '/' + bucket + '/prod/u/owner-1/o/id42');
  assert.equal(res.headers.host[0].value, s3Endpoint);
  assert.equal(hasValidOriginSignature(res, 'edge-test-id', activeKey), true);

  const putReq = presignedRequestFor('PUT', {
    uri: '/' + bucket + '/prod/u/owner-1/o/id43',
    extraHeaders: { 'content-type': 'image/png' },
    cred: previousKey,
  });
  const putRes = await prefixedHandler(cfEvent(putReq));
  assert.equal(putRes.uri, '/' + bucket + '/prod/u/owner-1/o/id43');
  assert.equal(putRes.headers.host[0].value, s3Endpoint);
  assert.equal(hasValidOriginSignature(putRes, 'edge-test-id', previousKey), true);
});

test('rejects query injection, legacy/NamedKey paths, traversal, wrong host/bucket, and missing/malformed modelReadKeys', async () => {
  const handler = createHandler({ bucket, region, s3Endpoint, viewerHost }, async () => ({
    active: activeKey,
    modelReadKeys: { k1: modelKey1 },
  }));
  const validTok = signModelToken();

  assert.equal((await handler(cfEvent(modelRequestFor('PUT', validTok)))).status, '405');
  assert.equal((await handler(cfEvent(modelRequestFor('GET', null)))).status, '403');
  assert.equal((await handler(cfEvent(modelRequestFor('GET', validTok, { extraQuery: 'X-Amz-Expires=999' })))).status, '403');
  assert.equal((await handler(cfEvent(modelRequestFor('GET', validTok, { extraQuery: 'response-content-type=text/html' })))).status, '403');
  assert.equal((await handler(cfEvent(modelRequestFor('GET', signModelToken({ host: 'wrong.example.com' }))))).status, '403');
  assert.equal((await handler(cfEvent(modelRequestFor('GET', signModelToken({ bucketName: 'other-bucket' }))))).status, '403');

  for (const badKey of [
    'u/owner-1/docs/report.pdf',
    'u/owner-1/files/f_99',
    'u/owner-1/images/uploaded/pic_1.webp',
    'u/owner-1/o/extra/nested',
    'u/owner-1/o/../escape',
  ]) {
    const denied = await handler(cfEvent(modelRequestFor('GET', signModelToken({ objKey: badKey }))));
    assert.equal(denied.status, '403', 'expected 403 for key: ' + badKey);
    assert.equal(denied.headers['content-security-policy'][0].value, 'sandbox');
    assert.equal(denied.headers['x-content-type-options'][0].value, 'nosniff');
  }

  assert.equal((await handler(cfEvent(modelRequestFor('GET', signModelToken({ contentType: 'image/svg+xml' }))))).status, '403');
  assert.equal((await handler(cfEvent(modelRequestFor('GET', signModelToken({ contentDisposition: 'inline' }))))).status, '403');

  const noModelKeys = createHandler({ bucket, region, s3Endpoint, viewerHost }, async () => ({ active: activeKey }));
  assert.equal((await noModelKeys(cfEvent(modelRequestFor('GET', validTok)))).status, '403');

  const badModelKeys = createHandler({ bucket, region, s3Endpoint, viewerHost }, async () => ({
    active: activeKey,
    modelReadKeys: { k1: 'short' },
  }));
  assert.equal((await badModelKeys(cfEvent(modelRequestFor('GET', validTok)))).status, '503');
});

test('viewer function and CloudFormation template enforce managed FREE vs custom PAYG policies, /model query guard, and vendor neutrality', () => {
  const cfg = rendered.Resources.Distribution.Properties.DistributionConfig;
  assert.equal(cfg.Origins[0].DomainName, s3Endpoint);
  assert.equal(cfg.Origins[0].CustomOriginConfig.OriginKeepaliveTimeout, 60);
  assert.equal(rendered.Resources.Function.Properties.MemorySize, 512);
  assert.equal(cfg.CacheBehaviors.length, 1);
  assert.equal(cfg.CacheBehaviors[0].PathPattern, '/model');
  assert.deepEqual(cfg.CacheBehaviors[0].AllowedMethods, ['GET', 'HEAD', 'OPTIONS']);
  assert.deepEqual(cfg.CacheBehaviors[0].CachedMethods, ['GET', 'HEAD']);
  assert.equal(cfg.CacheBehaviors[0].CachePolicyId, '4135ea2d-6df8-44a3-9df3-4b5a84be39ad');
  assert.equal(cfg.CacheBehaviors[0].OriginRequestPolicyId, '216adef6-5c7f-47e4-b989-5492eafa07d3');
  assert.equal(cfg.CacheBehaviors[0].ResponseHeadersPolicyId, 'eaab4381-ed33-4a86-88ca-d9558dc6cd63');
  assert.equal(rendered.Resources.Subscription.Properties.PlanTier, 'FREE');
  assert.equal('ResponseHeadersPolicy' in rendered.Resources, false);
  assert.deepEqual(rendered.Resources.Function.Properties.Code, {
    S3Bucket: codeS3Bucket,
    S3Key: codeS3Key,
  });
  assert.equal('ZipFile' in rendered.Resources.Function.Properties.Code, false);
  const handlerSource = renderHandler({
    secretArn, secretVersionId, domain: viewerHost, bucket, region, s3Endpoint,
  });
  const expectedSourceSha = createHash('sha256').update(handlerSource).digest('hex');
  const expectedVersion = createHash('sha256')
    .update(handlerSource)
    .update('\0' + JSON.stringify({ runtime: 'nodejs22.x', memorySize: 512, timeout: 5 }))
    .digest('hex');
  const expectedVersionId = 'Version' + expectedVersion.slice(0, 12);
  assert.equal('Version' in rendered.Resources, false);
  assert.equal(rendered.Resources[expectedVersionId].Type, 'AWS::Lambda::Version');
  assert.equal(rendered.Resources[expectedVersionId].DeletionPolicy, 'Retain');
  assert.equal(rendered.Resources[expectedVersionId].UpdateReplacePolicy, 'Retain');
  assert.equal(rendered.Resources[expectedVersionId].Properties.Description, expectedVersion);
  assert.deepEqual(cfg.CacheBehaviors[0].LambdaFunctionAssociations[0].LambdaFunctionARN, { Ref: expectedVersionId });
  assert.deepEqual(cfg.DefaultCacheBehavior.LambdaFunctionAssociations[0].LambdaFunctionARN, { Ref: expectedVersionId });

  const payg = template({
    secretArn, certificateArn, secretVersionId,
    domain: viewerHost, bucket, region, s3Endpoint,
    codeS3Bucket, codeS3Key, codeS3Version: 'v123',
    pricingPlan: 'PAYG',
  });
  assert.deepEqual(payg.Resources.Function.Properties.Code, {
    S3Bucket: codeS3Bucket,
    S3Key: codeS3Key,
    S3ObjectVersion: 'v123',
  });
  const defaultKey = template({
    secretArn, certificateArn, secretVersionId,
    domain: viewerHost, bucket, region, s3Endpoint,
    codeS3Bucket,
  });
  assert.deepEqual(defaultKey.Resources.Function.Properties.Code, {
    S3Bucket: codeS3Bucket,
    S3Key: 'lambda-edge/handler-' + expectedSourceSha + '.zip',
  });
  assert.throws(() => template({
    secretArn, certificateArn, secretVersionId,
    domain: viewerHost, bucket, region, s3Endpoint,
  }), /codeS3Bucket/);
  assert.equal('Subscription' in payg.Resources, false);
  assert.equal('WebACL' in payg.Resources, false);
  const rhp = payg.Resources.ResponseHeadersPolicy.Properties.ResponseHeadersPolicyConfig;
  assert.equal(rhp.SecurityHeadersConfig.ContentSecurityPolicy.ContentSecurityPolicy, 'sandbox');
  assert.equal(rhp.SecurityHeadersConfig.ContentSecurityPolicy.Override, true);
  assert.equal(rhp.SecurityHeadersConfig.ContentTypeOptions.Override, true);
  assert.equal(rhp.SecurityHeadersConfig.ReferrerPolicy.ReferrerPolicy, 'no-referrer');
  assert.deepEqual(rhp.CorsConfig.AccessControlAllowMethods.Items, ['GET', 'HEAD', 'PUT', 'OPTIONS']);
  assert.deepEqual(payg.Resources.Distribution.Properties.DistributionConfig.CacheBehaviors[0].ResponseHeadersPolicyId, { Ref: 'ResponseHeadersPolicy' });
  assert.deepEqual(payg.Resources.Distribution.Properties.DistributionConfig.DefaultCacheBehavior.ResponseHeadersPolicyId, { Ref: 'ResponseHeadersPolicy' });

  // Viewer function /model query guard and read-only header preservation
  assert.equal(viewerHandler({ request: { uri: '/model', method: 'OPTIONS' } }).statusCode, 204);
  assert.equal(viewerHandler({ request: { uri: '/model', method: 'PUT' } }).statusCode, 405);
  assert.equal(viewerHandler({ request: { uri: '/model', method: 'GET', querystring: {} } }).statusCode, 403);
  assert.equal(viewerHandler({ request: { uri: '/model', method: 'GET', querystring: { token: { value: 'a.b' }, extra: { value: '1' } } } }).statusCode, 403);
  assert.equal(viewerHandler({ request: { uri: '/model', method: 'HEAD', querystring: { token: { value: 'a.b', multiValue: [{ value: 'a.b' }, { value: 'c.d' }] } } } }).statusCode, 403);
  assert.equal(viewerHandler({ request: { uri: '/' + bucket + '/', method: 'GET' } }).statusCode, 404);

  const modelReq = {
    uri: '/model',
    method: 'GET',
    querystring: { token: { value: 'a.b' } },
    headers: {
      cookie: { value: 'drop' },
      'cdn-loop': { value: 'CloudFront' },
      via: { value: '1.1 cloudfront' },
      'content-length': { value: '0' },
      'transfer-encoding': { value: 'chunked' },
      host: { value: viewerHost },
    },
  };
  assert.equal(viewerHandler({ request: modelReq }), modelReq);
  assert.equal('cookie' in modelReq.headers, false);
  assert.equal(modelReq.headers['cdn-loop'].value, 'CloudFront');
  assert.equal(modelReq.headers.via.value, '1.1 cloudfront');
  assert.equal(modelReq.headers['content-length'].value, '0');
  assert.equal(modelReq.headers['transfer-encoding'].value, 'chunked');

  const bucketReq = {
    uri: '/' + bucket + '/u/owner-1/o/abc',
    method: 'GET',
    headers: {
      cookie: { value: 'drop' },
      'cdn-loop': { value: 'CloudFront' },
      via: { value: '1.1 cloudfront' },
      host: { value: viewerHost },
    },
  };
  assert.equal(viewerHandler({ request: bucketReq }), bucketReq);
  assert.equal('cookie' in bucketReq.headers, false);
  assert.equal(bucketReq.headers['cdn-loop'].value, 'CloudFront');
  assert.equal(bucketReq.headers.via.value, '1.1 cloudfront');

  const res = { statusCode: 200, headers: {} };
  viewerHandler({ response: res });
  assert.equal(res.headers['content-security-policy'].value, 'sandbox');
  assert.equal(res.headers['x-content-type-options'].value, 'nosniff');
});

test('renderHandler and CLI --write-handler write index.js and report its SHA-256', () => {
  const dir = mkdtempSync(join(tmpdir(), 'mochy-edge-handler-'));
  try {
    const out = execFileSync(process.execPath, [
      join(__dirname, 'template.js'),
      '--write-handler', dir,
      '--secret-arn', secretArn,
      '--secret-version-id', secretVersionId,
      '--domain', viewerHost,
      '--bucket', bucket,
      '--region', region,
      '--s3-endpoint', s3Endpoint,
    ], { encoding: 'utf8' }).trim();
    const written = readFileSync(join(dir, 'index.js'), 'utf8');
    const expected = renderHandler({
      secretArn, secretVersionId, domain: viewerHost, bucket, region, s3Endpoint,
    });
    assert.equal(written, expected);
    assert.ok(Buffer.byteLength(written, 'utf8') > 4096, 'handler source exceeds inline ZipFile 4 KiB limit');
    const sha = createHash('sha256').update(written).digest('hex');
    assert.equal(out, sha + '  ' + join(dir, 'index.js'));
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('memorySize defaults to 512 MB, validates bounds, supports CLI --memory-size, and publishes a new Lambda::Version', () => {
  const baseOpts = {
    secretArn,
    certificateArn,
    secretVersionId,
    domain: viewerHost,
    bucket,
    region,
    s3Endpoint,
    codeS3Bucket,
  };
  const versionEntry = tpl => {
    const entries = Object.entries(tpl.Resources).filter(([, res]) => res.Type === 'AWS::Lambda::Version');
    assert.equal(entries.length, 1);
    return entries[0];
  };

  const defTpl = template(baseOpts);
  const customTpl = template({ ...baseOpts, memorySize: 1024 });
  const minTpl = template({ ...baseOpts, memorySize: '128' });
  const maxTpl = template({ ...baseOpts, memorySize: 10240 });

  assert.equal(defTpl.Resources.Function.Properties.MemorySize, 512);
  assert.equal(customTpl.Resources.Function.Properties.MemorySize, 1024);
  assert.equal(minTpl.Resources.Function.Properties.MemorySize, 128);
  assert.equal(maxTpl.Resources.Function.Properties.MemorySize, 10240);

  // S3 zip key hashes handler source only, while Lambda::Version logical ID and Description change with memorySize.
  assert.equal(customTpl.Resources.Function.Properties.Code.S3Key, defTpl.Resources.Function.Properties.Code.S3Key);
  const [defVerId, defVer] = versionEntry(defTpl);
  const [customVerId, customVer] = versionEntry(customTpl);
  assert.notEqual(customVerId, defVerId);
  assert.notEqual(customVer.Properties.Description, defVer.Properties.Description);
  assert.equal(customVer.DeletionPolicy, 'Retain');
  assert.equal(customVer.UpdateReplacePolicy, 'Retain');
  assert.deepEqual(
    customTpl.Resources.Distribution.Properties.DistributionConfig.CacheBehaviors[0].LambdaFunctionAssociations[0].LambdaFunctionARN,
    { Ref: customVerId }
  );
  assert.deepEqual(
    customTpl.Resources.Distribution.Properties.DistributionConfig.DefaultCacheBehavior.LambdaFunctionAssociations[0].LambdaFunctionARN,
    { Ref: customVerId }
  );

  // CLI --memory-size flag parses and matches template() output.
  const cliOut = execFileSync(process.execPath, [
    join(__dirname, 'template.js'),
    '--secret-arn', secretArn,
    '--certificate-arn', certificateArn,
    '--secret-version-id', secretVersionId,
    '--domain', viewerHost,
    '--bucket', bucket,
    '--region', region,
    '--s3-endpoint', s3Endpoint,
    '--code-s3-bucket', codeS3Bucket,
    '--memory-size', '1024',
  ], { encoding: 'utf8' });
  const cliTpl = JSON.parse(cliOut);
  assert.equal(cliTpl.Resources.Function.Properties.MemorySize, 1024);
  assert.equal(cliTpl.Resources.Distribution.Properties.DistributionConfig.Origins[0].CustomOriginConfig.OriginKeepaliveTimeout, 60);
  const [cliVerId] = versionEntry(cliTpl);
  assert.equal(cliVerId, customVerId);

  for (const invalid of [127, 10241, 0, -512, 512.5, '512.5', '512mb', '0512', '', null, NaN]) {
    assert.throws(() => template({ ...baseOpts, memorySize: invalid }), /memorySize/);
  }
});
