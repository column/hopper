# hopper's terraform step on the bastion: terraform in one root of ~/column at
# a pushed commit, in a worktree of its own, so ~/column stays on main.
# Everything it prints goes to stderr. A plan writes the saved plan file to
# stdout, where hopper keeps it; an apply runs the plan file hopper sent
# beside it. The fourth argument is the AWS profile to run as, or - for
# the default credentials; an apply's fifth is the sha256 of the sealed plan
# file Ben approved, which the laptop checked before it opened the file.
set -euo pipefail
exec 3>&1 1>&2
mode=$1 ref=$2 root=$3 profile=$4
if [ "$profile" != - ]; then
	export AWS_PROFILE=$profile
fi
work=$PWD
repo=$HOME/column
for _ in $(seq 60); do
	[ -d "$repo/.git" ] && break
	echo "hopper: waiting for the bastion to finish cloning column/column into ~/column"
	sleep 5
done
if [ ! -d "$repo/.git" ]; then
	echo "hopper: ~/column is still missing after 5 minutes; the bastion's clone may have failed"
	exit 1
fi
echo "hopper: fetching $ref"
git -C "$repo" fetch --quiet --no-tags origin "$ref"
src=$work/src
git -C "$repo" worktree add --quiet --detach "$src" "$ref"
trap 'git -C "$repo" worktree remove --force "$src" >/dev/null 2>&1 || true' EXIT
if [ ! -d "$src/$root" ]; then
	echo "hopper: $root is not a directory at $ref"
	exit 1
fi
cd "$src/$root"
export TF_IN_AUTOMATION=1 TF_INPUT=0
terraform init -input=false -no-color
case $mode in
plan)
	terraform plan -lock=false -input=false -no-color -out="$work/plan.tfplan"
	cat "$work/plan.tfplan" >&3
	;;
apply)
	# The checkout goes when the step ends, and the bastion within the hour,
	# so state kept on it would go too.
	backend=.terraform/terraform.tfstate
	if [ ! -f "$backend" ]; then
		echo "hopper: $root has no backend block, so its state would be lost with the bastion; nothing was applied"
		exit 1
	fi
	if grep -q '"type": *"local"' "$backend"; then
		echo "hopper: $root keeps local state, which would be lost with the bastion; apply needs a remote backend; nothing was applied"
		exit 1
	fi
	terraform apply -input=false -no-color "$work/plan.tfplan"
	;;
*)
	echo "hopper: unknown mode $mode"
	exit 1
	;;
esac
