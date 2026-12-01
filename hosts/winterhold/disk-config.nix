# winterhold's NVMe: an ESP plus one LUKS2 container holding btrfs subvolumes and the hibernate swapfile.
{ ... }:

{
  disko.devices.disk.main = {
    device = "/dev/nvme0n1";
    type = "disk";
    content = {
      type = "gpt";
      partitions = {
        esp = {
          size = "1G";
          type = "EF00";
          content = {
            type = "filesystem";
            format = "vfat";
            mountpoint = "/boot";
            mountOptions = [ "umask=0077" ];
          };
        };
        # /dev/disk/by-partlabel/disk-main-luks. The install sets the
        # passphrase from the file nixos-anywhere copies in with
        # --disk-encryption-keys.
        luks = {
          size = "100%";
          content = {
            type = "luks";
            name = "cryptroot";
            passwordFile = "/tmp/winterhold-luks.key";
            settings.allowDiscards = true;
            # Slot 0 is the passphrase; a TPM2+PIN slot is enrolled by hand
            # (docs in hosts/winterhold/configuration.nix). With this the
            # initrd asks for the PIN first and falls back to the passphrase.
            settings.crypttabExtraOpts = [ "tpm2-device=auto" ];
            content = {
              type = "btrfs";
              extraArgs = [ "-f" ];
              subvolumes = {
                "@" = {
                  mountpoint = "/";
                  mountOptions = [ "compress=zstd" "noatime" ];
                };
                "@home" = {
                  mountpoint = "/home";
                  mountOptions = [ "compress=zstd" "noatime" ];
                };
                "@nix" = {
                  mountpoint = "/nix";
                  mountOptions = [ "compress=zstd" "noatime" ];
                };
                # Swapfile at least the size of RAM (28 GB), for hibernate.
                "@swap" = {
                  mountpoint = "/.swapvol";
                  swap.swapfile.size = "32G";
                };
              };
            };
          };
        };
      };
    };
  };
}
