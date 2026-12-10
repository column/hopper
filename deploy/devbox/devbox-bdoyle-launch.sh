#!/usr/bin/env bash
set -euo pipefail

REGION=us-west-2
AZ=us-west-2a
APP_DEV_ACCOUNT=017428941925
OWNER=bdoyle
NAME=devbox-bdoyle
INSTANCE_TYPE=m7i.4xlarge
HOME_GB=200
# devbox-instance-<owner> (terraform/prodv2/devbox-readonly.tf): the box's only AWS credentials, which can assume
# devbox-readonly-<owner> in each account and nothing else.
INSTANCE_PROFILE=${INSTANCE_PROFILE:-}
INIT_SCRIPT=${INIT_SCRIPT:-$(dirname "$0")/devbox-bdoyle-init.sh}

AWS=(aws --region "$REGION")

[[ -n "$INSTANCE_PROFILE" ]] || {
  echo "Set INSTANCE_PROFILE to the box's instance profile (devbox-instance-$OWNER) and retry." >&2
  exit 1
}

account=$("${AWS[@]}" sts get-caller-identity --query Account --output text)
if [[ "$account" != "$APP_DEV_ACCOUNT" ]]; then
  echo "Credentials are for account $account, not app-dev ($APP_DEV_ACCOUNT). Set AWS_PROFILE and retry." >&2
  exit 1
fi
[[ -f "$INIT_SCRIPT" ]] || { echo "Missing $INIT_SCRIPT" >&2; exit 1; }

existing=$("${AWS[@]}" ec2 describe-instances \
  --filters "Name=tag:devbox-owner,Values=$OWNER" "Name=instance-state-name,Values=pending,running,stopping,stopped" \
  --query 'Reservations[].Instances[].InstanceId' --output text)
if [[ -n "$existing" ]]; then
  echo "A devbox for $OWNER already exists: $existing" >&2
  exit 1
fi

vpc=$("${AWS[@]}" ec2 describe-vpcs --filters Name=is-default,Values=true --query 'Vpcs[0].VpcId' --output text)
subnet=$("${AWS[@]}" ec2 describe-subnets \
  --filters "Name=vpc-id,Values=$vpc" "Name=availability-zone,Values=$AZ" "Name=map-public-ip-on-launch,Values=true" \
  --query 'Subnets[0].SubnetId' --output text)
echo "VPC $vpc, subnet $subnet"

sg=$("${AWS[@]}" ec2 describe-security-groups \
  --filters "Name=vpc-id,Values=$vpc" "Name=group-name,Values=$NAME" \
  --query 'SecurityGroups[0].GroupId' --output text)
if [[ "$sg" == "None" ]]; then
  sg=$("${AWS[@]}" ec2 create-security-group --vpc-id "$vpc" --group-name "$NAME" \
    --description "$NAME: no inbound rules, reached over the tailnet" \
    --tag-specifications "ResourceType=security-group,Tags=[{Key=Name,Value=$NAME},{Key=devbox-owner,Value=$OWNER}]" \
    --query GroupId --output text)
  echo "Created security group $sg (no inbound rules)"
else
  echo "Using security group $sg"
fi

vol=$("${AWS[@]}" ec2 describe-volumes \
  --filters "Name=tag:Name,Values=$NAME-home" "Name=tag:devbox-owner,Values=$OWNER" \
  --query 'Volumes[0].VolumeId' --output text)
if [[ "$vol" == "None" ]]; then
  vol=$("${AWS[@]}" ec2 create-volume --availability-zone "$AZ" --size "$HOME_GB" --volume-type gp3 --encrypted \
    --tag-specifications "ResourceType=volume,Tags=[{Key=Name,Value=$NAME-home},{Key=devbox-owner,Value=$OWNER},{Key=devbox-snapshot,Value=hourly}]" \
    --query VolumeId --output text)
  echo "Created home volume $vol (${HOME_GB} GB)"
else
  "${AWS[@]}" ec2 create-tags --resources "$vol" --tags Key=devbox-snapshot,Value=hourly
  echo "Using home volume $vol"
fi

read -rsp "Tailscale auth key for $NAME (one-off, tag:bdoyle-devbox): " ts_authkey
echo
[[ "$ts_authkey" =~ ^tskey-auth-[A-Za-z0-9-]+$ ]] || { echo "That does not look like an auth key." >&2; exit 1; }

userdata=$(mktemp)
trap 'rm -f "$userdata"' EXIT
sed "s|^TS_AUTHKEY=.*|TS_AUTHKEY=$ts_authkey|" "$INIT_SCRIPT" > "$userdata"
unset ts_authkey

id=$("${AWS[@]}" ec2 run-instances \
  --image-id resolve:ssm:/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-x86_64 \
  --instance-type "$INSTANCE_TYPE" \
  --subnet-id "$subnet" \
  --security-group-ids "$sg" \
  --iam-instance-profile "Name=$INSTANCE_PROFILE" \
  --metadata-options "HttpTokens=required,HttpEndpoint=enabled,HttpPutResponseHopLimit=1" \
  --block-device-mappings 'DeviceName=/dev/xvda,Ebs={VolumeSize=50,VolumeType=gp3,Encrypted=true,DeleteOnTermination=true}' \
  --user-data "file://$userdata" \
  --tag-specifications \
    "ResourceType=instance,Tags=[{Key=Name,Value=$NAME},{Key=devbox-owner,Value=$OWNER}]" \
    "ResourceType=volume,Tags=[{Key=Name,Value=$NAME-root},{Key=devbox-owner,Value=$OWNER}]" \
  --query 'Instances[0].InstanceId' --output text)
echo "Launched $id; waiting for it to run"
"${AWS[@]}" ec2 wait instance-running --instance-ids "$id"

"${AWS[@]}" ec2 wait volume-available --volume-ids "$vol"
"${AWS[@]}" ec2 attach-volume --volume-id "$vol" --instance-id "$id" --device /dev/xvdf >/dev/null
echo "Attached $vol as /dev/xvdf (DeleteOnTermination=false: it outlives the instance)"

"${AWS[@]}" ec2 describe-instances --instance-ids "$id" \
  --query 'Reservations[0].Instances[0].{Id:InstanceId,State:State.Name,Imds:MetadataOptions.HttpTokens,Tags:Tags}' --output json
"${AWS[@]}" ec2 describe-volumes --volume-ids "$vol" \
  --query 'Volumes[0].{Id:VolumeId,Size:Size,DeleteOnTermination:Attachments[0].DeleteOnTermination,Tags:Tags}' --output json

cat <<EOF

Init takes several minutes. Follow it with:
  aws --region $REGION ec2 get-console-output --instance-id $id --latest --output text | tail -40
The box joins the tailnet as $NAME once the Tailscale step finishes.
EOF
