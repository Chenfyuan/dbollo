package kms

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	awskms "github.com/aws/aws-sdk-go-v2/service/kms"
)

// AWSKMS wraps data keys with an AWS KMS symmetric key. Credentials and
// region come from the SDK's default chain (environment, shared config,
// web identity / IRSA, ECS and EC2 instance roles); ?region= and
// ?endpoint= override them (the endpoint is for VPC endpoints, FIPS
// endpoints and LocalStack). Every wrap carries the encryption context
// {"dbollo-dek": "<version>"}, which shows up in CloudTrail and can be
// required by the key policy. Automatic key rotation in KMS is transparent.
type AWSKMS struct {
	cli    *awskms.Client
	key    string
	region string
}

func newAWSKMS(ctx context.Context, key string, q url.Values) (*AWSKMS, error) {
	var opts []func(*config.LoadOptions) error
	if r := q.Get("region"); r != "" {
		opts = append(opts, config.WithRegion(r))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("awskms: %w", err)
	}
	if cfg.Region == "" {
		return nil, errors.New("awskms: no region: set AWS_REGION or ?region=")
	}
	cli := awskms.NewFromConfig(cfg, func(o *awskms.Options) {
		if ep := q.Get("endpoint"); ep != "" {
			o.BaseEndpoint = aws.String(ep)
		}
	})
	k := &AWSKMS{cli: cli, key: key, region: cfg.Region}
	if _, err := cli.DescribeKey(ctx, &awskms.DescribeKeyInput{KeyId: aws.String(key)}); err != nil {
		return nil, fmt.Errorf("awskms: key %s: %w", key, err)
	}
	return k, nil
}

func (k *AWSKMS) ID() string          { return "awskms:" + k.key }
func (k *AWSKMS) Owns(id string) bool { return id == k.ID() }
func (k *AWSKMS) String() string      { return "AWS KMS key " + k.key + " (" + k.region + ")" }

func (k *AWSKMS) Wrap(ctx context.Context, dek []byte, aad string) (string, error) {
	out, err := k.cli.Encrypt(ctx, &awskms.EncryptInput{KeyId: aws.String(k.key), Plaintext: dek,
		EncryptionContext: map[string]string{"dbollo-dek": aad}})
	if err != nil {
		return "", fmt.Errorf("awskms encrypt: %w", err)
	}
	return base64.StdEncoding.EncodeToString(out.CiphertextBlob), nil
}

func (k *AWSKMS) Unwrap(ctx context.Context, _, blob, aad string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(blob)
	if err != nil {
		return nil, err
	}
	out, err := k.cli.Decrypt(ctx, &awskms.DecryptInput{KeyId: aws.String(k.key), CiphertextBlob: raw,
		EncryptionContext: map[string]string{"dbollo-dek": aad}})
	if err != nil {
		return nil, fmt.Errorf("awskms decrypt: %w", err)
	}
	return out.Plaintext, nil
}
