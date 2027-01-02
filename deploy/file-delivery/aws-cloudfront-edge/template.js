'use strict';

// Generate a vendor-neutral CloudFormation template for AWS CloudFront + Lambda@Edge L3-B delivery.
// Requires path-style S3 endpoints (use_path_style=true) and static S3 access keys.
const { mkdirSync, readFileSync, writeFileSync } = require('node:fs');
const { createHash } = require('node:crypto');
const { join } = require('node:path');
const { normalizeEndpointHost } = require('./index');

function renderHandler(options) {
  if (!options || typeof options !== 'object') {
    throw new Error('Expected options object');
  }
  const {
    secretArn,
    secretVersionId,
    domain,
    bucket,
    region,
    s3Endpoint,
    keyPrefix = '',
  } = options;

  if (!/^arn:aws:secretsmanager:us-east-1:\d{12}:secret:[\w/+=.@-]+$/.test(secretArn || '') ||
      !/^[A-Za-z0-9/_+=.-]{16,128}$/.test(secretVersionId || '')) {
    throw new Error('Expected us-east-1 Secrets Manager ARN and secret version ID');
  }
  if (!domain || typeof domain !== 'string' || !bucket || typeof bucket !== 'string' ||
      bucket.includes('/') || !region || typeof region !== 'string') {
    throw new Error('Expected non-empty domain, bucket, and region');
  }

  const originDomain = normalizeEndpointHost(s3Endpoint);
  const handlerCfg = {
    bucket,
    region,
    s3Endpoint: originDomain,
    viewerHost: domain,
  };
  if (keyPrefix) handlerCfg.keyPrefix = keyPrefix;

  return readFileSync(join(__dirname, 'index.js'), 'utf8') +
    '\nexports.handler = createHandler(' + JSON.stringify(handlerCfg) +
    ', secretReader(' + JSON.stringify(secretArn) + ', ' + JSON.stringify(secretVersionId) + '));\n';
}

function parseMemorySize(raw) {
  if (raw === undefined) return 512;
  let value;
  if (typeof raw === 'number') {
    value = raw;
  } else if (typeof raw === 'string' && /^[1-9]\d*$/.test(raw)) {
    value = Number(raw);
  } else {
    throw new Error('memorySize must be an integer between 128 and 10240');
  }
  if (!Number.isInteger(value) || value < 128 || value > 10240) {
    throw new Error('memorySize must be an integer between 128 and 10240');
  }
  return value;
}

function template(options) {
  if (!options || typeof options !== 'object') {
    throw new Error('Expected options object');
  }
  const {
    secretArn,
    certificateArn,
    secretVersionId,
    domain,
    bucket,
    region,
    s3Endpoint,
    codeS3Bucket,
    codeS3Key = '',
    codeS3Version = '',
    pricingPlan = 'FREE',
    memorySize,
  } = options;

  if (!/^arn:aws:acm:us-east-1:\d{12}:certificate\/[a-f0-9-]{36}$/.test(certificateArn || '')) {
    throw new Error('Expected us-east-1 ACM certificate ARN');
  }
  if (!codeS3Bucket || typeof codeS3Bucket !== 'string' || codeS3Bucket.includes('/')) {
    throw new Error('Expected non-empty codeS3Bucket for Lambda@Edge deployment package');
  }
  if (codeS3Key && typeof codeS3Key !== 'string') {
    throw new Error('Expected string codeS3Key');
  }
  if (codeS3Version && typeof codeS3Version !== 'string') {
    throw new Error('Expected string codeS3Version');
  }
  if (pricingPlan !== 'FREE' && pricingPlan !== 'PAYG') {
    throw new Error('pricingPlan must be FREE or PAYG');
  }

  const runtime = 'nodejs22.x';
  const timeout = 5;
  const resolvedMemorySize = parseMemorySize(memorySize);

  const originDomain = normalizeEndpointHost(s3Endpoint);
  const source = renderHandler(options);
  const guardCode = 'var BUCKET_PREFIX = ' + JSON.stringify('/' + bucket + '/') + ';\n' +
    readFileSync(join(__dirname, 'viewer.js'), 'utf8');
  const sourceSha256 = createHash('sha256').update(source).digest('hex');
  const version = createHash('sha256')
    .update(source)
    .update('\0' + JSON.stringify({ runtime, memorySize: resolvedMemorySize, timeout }))
    .digest('hex');
  const versionResourceId = 'Version' + version.slice(0, 12);
  const resolvedS3Key = codeS3Key || ('lambda-edge/handler-' + sourceSha256 + '.zip');
  const code = { S3Bucket: codeS3Bucket, S3Key: resolvedS3Key };
  if (codeS3Version) code.S3ObjectVersion = codeS3Version;

  const ref = Ref => ({ Ref });
  const attr = (id, name) => ({ 'Fn::GetAtt': [id, name] });
  const responseHeadersPolicyId = pricingPlan === 'PAYG'
    ? ref('ResponseHeadersPolicy')
    : 'eaab4381-ed33-4a86-88ca-d9558dc6cd63'; // Managed-CORS-with-preflight-and-SecurityHeadersPolicy
  const behaviorPolicies = {
    CachePolicyId: '4135ea2d-6df8-44a3-9df3-4b5a84be39ad', // CachingDisabled
    OriginRequestPolicyId: '216adef6-5c7f-47e4-b989-5492eafa07d3', // Managed-AllViewer
    ResponseHeadersPolicyId: responseHeadersPolicyId,
  };
  const functionAssociations = [
    { EventType: 'viewer-request', FunctionARN: attr('Guard', 'FunctionARN') },
    { EventType: 'viewer-response', FunctionARN: attr('Guard', 'FunctionARN') },
  ];
  const lambdaAssociations = [{
    EventType: 'origin-request', LambdaFunctionARN: ref(versionResourceId), IncludeBody: false,
  }];

  const distributionConfig = {
    Enabled: true,
    Aliases: [domain],
    HttpVersion: 'http2and3',
    IPV6Enabled: true,
    PriceClass: 'PriceClass_All',
    ViewerCertificate: {
      AcmCertificateArn: certificateArn,
      SslSupportMethod: 'sni-only',
      MinimumProtocolVersion: 'TLSv1.2_2021',
    },
    Origins: [{
      Id: 'S3Origin',
      DomainName: originDomain,
      CustomOriginConfig: {
        OriginProtocolPolicy: 'https-only',
        OriginSSLProtocols: ['TLSv1.2'],
        OriginKeepaliveTimeout: 60,
      },
    }],
    CacheBehaviors: [{
      PathPattern: '/model',
      TargetOriginId: 'S3Origin',
      ViewerProtocolPolicy: 'https-only',
      Compress: false,
      AllowedMethods: ['GET', 'HEAD', 'OPTIONS'],
      CachedMethods: ['GET', 'HEAD'],
      ...behaviorPolicies,
      FunctionAssociations: functionAssociations,
      LambdaFunctionAssociations: lambdaAssociations,
    }],
    DefaultCacheBehavior: {
      TargetOriginId: 'S3Origin',
      ViewerProtocolPolicy: 'https-only',
      Compress: false,
      AllowedMethods: ['GET', 'HEAD', 'OPTIONS', 'PUT', 'POST', 'PATCH', 'DELETE'],
      ...behaviorPolicies,
      FunctionAssociations: functionAssociations,
      LambdaFunctionAssociations: lambdaAssociations,
    },
    CustomErrorResponses: [400, 403, 404, 500, 502, 503, 504].map(ErrorCode => ({
      ErrorCode, ErrorCachingMinTTL: 0,
    })),
  };

  const resources = {
    Role: {
      Type: 'AWS::IAM::Role',
      Properties: {
        AssumeRolePolicyDocument: {
          Version: '2012-10-17',
          Statement: [{
            Effect: 'Allow', Action: 'sts:AssumeRole',
            Principal: { Service: ['lambda.amazonaws.com', 'edgelambda.amazonaws.com'] },
          }],
        },
        Policies: [{
          PolicyName: 'ReadSigningKey',
          PolicyDocument: {
            Version: '2012-10-17',
            Statement: [{ Effect: 'Allow', Action: 'secretsmanager:GetSecretValue', Resource: secretArn }],
          },
        }],
      },
    },
    Function: {
      Type: 'AWS::Lambda::Function',
      Properties: {
        Runtime: runtime, Handler: 'index.handler', MemorySize: resolvedMemorySize, Timeout: timeout,
        Role: attr('Role', 'Arn'), Code: code,
      },
    },
    Guard: {
      Type: 'AWS::CloudFront::Function',
      Properties: {
        Name: { 'Fn::Sub': '${AWS::StackName}-methods' },
        AutoPublish: true,
        FunctionConfig: { Comment: 'CORS preflight, method restriction, and sandbox response headers.', Runtime: 'cloudfront-js-2.0' },
        FunctionCode: guardCode,
      },
    },
    [versionResourceId]: {
      Type: 'AWS::Lambda::Version',
      DeletionPolicy: 'Retain',
      UpdateReplacePolicy: 'Retain',
      Properties: {
        FunctionName: ref('Function'), Description: version,
      },
    },
    Distribution: {
      Type: 'AWS::CloudFront::Distribution',
      Properties: { DistributionConfig: distributionConfig },
    },
  };

  const outputs = {
    DistributionDomain: { Value: attr('Distribution', 'DomainName') },
    DistributionId: { Value: ref('Distribution') },
    FunctionName: { Value: ref('Function') },
  };

  if (pricingPlan === 'FREE') {
    resources.WebACL = {
      Type: 'AWS::WAFv2::WebACL',
      Properties: {
        Name: { 'Fn::Sub': '${AWS::StackName}-files' },
        Scope: 'CLOUDFRONT',
        DefaultAction: { Allow: {} },
        VisibilityConfig: {
          CloudWatchMetricsEnabled: false, MetricName: 'MochyFiles', SampledRequestsEnabled: false,
        },
        Rules: [],
      },
    };
    resources.Subscription = {
      Type: 'AWS::PricingPlanManager::Subscription',
      Properties: {
        PlanFamily: 'CloudFront', PlanTier: 'FREE',
        ResourceArns: [
          { 'Fn::Join': ['', ['arn:aws:cloudfront::', ref('AWS::AccountId'), ':distribution/', ref('Distribution')]] },
          attr('WebACL', 'Arn'),
        ],
      },
    };
    distributionConfig.WebACLId = attr('WebACL', 'Arn');
    outputs.PricingPlanStatus = { Value: attr('Subscription', 'Status') };
  } else {
    resources.ResponseHeadersPolicy = {
      Type: 'AWS::CloudFront::ResponseHeadersPolicy',
      Properties: {
        ResponseHeadersPolicyConfig: {
          Name: { 'Fn::Sub': '${AWS::StackName}-headers' },
          Comment: 'Enforce sandbox CSP, nosniff, no-referrer, no-store, and CORS on all responses.',
          CorsConfig: {
            AccessControlAllowCredentials: false,
            AccessControlAllowHeaders: {
              Items: [
                'Content-Type', 'Content-Length', 'x-amz-checksum-sha256', 'x-amz-meta-sha256',
                'Range', 'If-Range', 'If-None-Match', 'If-Modified-Since',
              ],
            },
            AccessControlAllowMethods: { Items: ['GET', 'HEAD', 'PUT', 'OPTIONS'] },
            AccessControlAllowOrigins: { Items: ['*'] },
            AccessControlExposeHeaders: { Items: ['*'] },
            AccessControlMaxAgeSec: 600,
            OriginOverride: true,
          },
          SecurityHeadersConfig: {
            ContentSecurityPolicy: { ContentSecurityPolicy: 'sandbox', Override: true },
            ContentTypeOptions: { Override: true },
            ReferrerPolicy: { ReferrerPolicy: 'no-referrer', Override: true },
          },
          CustomHeadersConfig: {
            Items: [{ Header: 'Cache-Control', Value: 'private, no-store', Override: true }],
          },
        },
      },
    };
  }

  return { Resources: resources, Outputs: outputs };
}

function parseArgs(argv) {
  const opts = {};
  for (let i = 0; i < argv.length; i += 2) {
    const flag = argv[i];
    const val = argv[i + 1];
    if (!flag || !flag.startsWith('--') || val === undefined) {
      throw new Error('Expected --flag value pairs');
    }
    const key = flag.slice(2).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
    opts[key] = val;
  }
  return opts;
}

if (require.main === module) {
  const opts = parseArgs(process.argv.slice(2));
  if (opts.writeHandler) {
    const source = renderHandler(opts);
    const sha256 = createHash('sha256').update(source).digest('hex');
    mkdirSync(opts.writeHandler, { recursive: true });
    const outPath = join(opts.writeHandler, 'index.js');
    writeFileSync(outPath, source, 'utf8');
    console.log(sha256 + '  ' + outPath);
  } else {
    console.log(JSON.stringify(template(opts), null, 2));
  }
}

template.renderHandler = renderHandler;
module.exports = template;
