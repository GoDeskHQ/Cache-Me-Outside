# Cloud VM Images (AWS, Azure, GCP)

Cache Me Outside reuses the same hardened Debian 12 cloud-init disk image (`packaging/cloud-init/cmo-node.yaml`) across on-premises hypervisors and public clouds. Each builder script supports `--dry-run`, writes a deterministic `manifest.json` and `SHA256SUMS`, and separates local image conversion from optional cloud import (`--import`).

## Prerequisites

- Base Debian 12 genericcloud qcow2 image (the same input used by `packaging/images/build-images.sh`).
- `qemu-img` (`qemu-utils`) and `sha256sum`.
- For `--import`: authenticated cloud CLI (`aws`, `az`, or `gcloud`) with least-privilege image import permissions.

## 1. AWS (EBS-Backed HVM AMI)

Produces a raw disk image with ENA networking, IMDSv2 required, and encrypted EBS root snapshot support:

```bash
# Local build only
./deploy/vm/build-aws-ami.sh \
  --base debian-12-genericcloud-amd64.qcow2 \
  --out dist/aws \
  --version v0.1.0-rc.7 \
  --arch x86_64

# Dry-run of build + S3 upload + EC2 snapshot import
./deploy/vm/build-aws-ami.sh \
  --base debian-12-genericcloud-amd64.qcow2 \
  --out dist/aws \
  --version v0.1.0-rc.7 \
  --region us-west-2 \
  --bucket my-cmo-staging \
  --import --dry-run
```

## 2. Azure (Fixed 1 MiB-Aligned Gen2 VHD)

Azure requires fixed-size VPC VHD files aligned to an exact 1 MiB boundary. `build-azure-vhd.sh` resizes the raw disk to an exact GiB multiple before converting with `subformat=fixed,force_size`:

```bash
./deploy/vm/build-azure-vhd.sh \
  --base debian-12-genericcloud-amd64.qcow2 \
  --out dist/azure \
  --version v0.1.0-rc.7 \
  --resource-group rg-cmo \
  --storage-account sacmoimages \
  --location westus2 \
  --import --dry-run
```

## 3. GCP (Compute Engine `disk.raw` Archive)

Compute Engine imports an `oldgnu` sparse `.tar.gz` containing `disk.raw` at the archive root with `VIRTIO_SCSI_MULTIQUEUE`, `GVNIC`, and `UEFI_COMPATIBLE` enabled:

```bash
./deploy/vm/build-gcp-image.sh \
  --base debian-12-genericcloud-amd64.qcow2 \
  --out dist/gcp \
  --version v0.1.0-rc.7 \
  --project my-cmo-project \
  --bucket my-cmo-staging \
  --import --dry-run
```

## 4. First-Boot Configuration & Verification

Pass `packaging/cloud-init/cmo-node.yaml` as instance user-data with fresh credentials (never placeholder passwords). Before publishing any image, run:

```bash
./deploy/vm/test-cloud-image-scripts.sh
```
