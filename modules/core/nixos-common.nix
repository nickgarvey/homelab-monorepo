# Baseline config for every NixOS host: common packages, nix settings, the ngarvey user and SSH.

{ config, lib, pkgs, inputs, ... }:
{
  imports = [
    ./nspawn-cleanup.nix
    ../networking/ipv6-accept-ra-routes.nix
    ../services/vector-agent.nix
    ./time.nix
  ];

  environment.systemPackages = with pkgs; [
    btop
    dig
    dmidecode
    efibootmgr
    file
    ghostty.terminfo  # For terminfo support when SSH'ing from Ghostty
    neovim
    pciutils
    tmux
    unzip
    usbutils
    wget
  ];

  nix.settings = {
    experimental-features = [ "nix-command" "flakes" ];
    # homelab: our celler cache (k8s/manifests/celler), with what the
    # workstations build. Hosts trust only its signing key, not the pushers.
    # nixos-raspberrypi: skyforge's Pi 5 kernel, for the hosts that build it.
    extra-substituters = [
      "https://cache.nixos-cuda.org"
      "https://celler.home.garvey.sh/homelab"
      "https://nixos-raspberrypi.cachix.org"
    ];
    extra-trusted-public-keys = [
      "cache.nixos-cuda.org:74DUi4Ye579gUqzH4ziL9IyiJBlDpMRn9MBN8oNan9M="
      "nixos-raspberrypi.cachix.org-1:4iMO9LXa8BqhU+Rpg6LQKiGa2lsNh/j2oiYLNOQ5sPI="
      "homelab:6sDcOpt7utnF/hUg3mhEM5J35n+Qh5XTIIckJayzRxw="
    ];
    # celler runs on k3s, whose nodes use this config too, and is reachable
    # only on the LAN: an unreachable cache costs one short timeout, then Nix
    # builds what it cannot substitute.
    connect-timeout = 5;
    fallback = true;
    trusted-users = [ "root" "ngarvey" ];
  };

  environment.variables = {
    EDITOR = "nvim";
    VISUAL = "nvim";
  };

  programs.git = {
    enable = true;
    lfs.enable = true;
  };

  # Keys only: ngarvey has passwordless sudo, so a guessed password would be root.
  services.openssh = {
    enable = true;
    settings = {
      PasswordAuthentication = false;
      KbdInteractiveAuthentication = false;
      # OpenBao's SSH user CA (docs/openbao.md): a certificate logs in as the
      # account named in its principals. authorized_keys still works alongside,
      # which is the break-glass path when OpenBao is down.
      TrustedUserCAKeys = "/etc/ssh/trusted-user-ca.pub";
    };
  };
  environment.etc."ssh/trusted-user-ca.pub".source = ../../pki/openbao/ssh-user-ca.pub;

  # No LLMNR responder or lookups: anyone on the LAN can answer a single-label
  # query, and nothing here resolves single-label names.
  services.resolved.settings.Resolve.LLMNR = "false";

  boot.supportedFilesystems.zfs = false;

  # Cap kept boot generations so /boot doesn't fill up.
  boot.loader.systemd-boot.configurationLimit = 5;

  # Suppress post-quantum key exchange warnings from SSH client
  programs.ssh.extraConfig = "WarnWeakCrypto no-pq-kex";

  nix.optimise.automatic = true;
  nix.gc = {
    automatic = true;
    dates = "weekly";
    options = "--delete-older-than 30d";
  };

  users.users.ngarvey = {
    isNormalUser = true;
    extraGroups = [ "wheel" "networkmanager" ];
    openssh.authorizedKeys.keys = [
      "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQCbmansQ84WUYb3frRU8CKPrZb6DdrfnHavtebK6JF5OQdK3C9nK6Xzoz6YKN4zISv7Vx+o7IReJNwjwV6JrUuOrcavBjTvMCgjotdnlYsk9gpuQjDd0MqHD6WdvuDSWxceKbCIP+6AGrVHKJRycFuLkF49f0fnDDy61+w0NWE3t/U1i2yiWOF+SlwvCxlvMYPFYkMWYarmi2Z3MXV1JCIEGwuv7nTQs/o1EEIk9G/YcjhiRMBRvYp6JaTJIXlpVeGpDp9K79VFWCSm6LdQENSWGwrfBeipdq9qRYHulbzTjWtF3LCcYQUm0Z8ZIIhnaqcqIHgFnYMSB79m/XhvKK3T"
      "ssh-mldsa44-ed25519 AAAAE3NzaC1tbGRzYTQ0LWVkMjU1MTkAAAVAiJV7SIgKvGgYcoM4wpyV4iRDJdkCkvLoYheOjryYLcwJIm936D7U14PrwhTUHqiYb4G8TB096iSzHvcrulhxKVMpI2swt/pUbyA6n6qahrkG8F/I8L7A+6oidA75EHQPHlFKg+6kAwXcZ1yt1oOzgV4y9kCyaeMSv0hKxeyr+x+0xlmnRSQaP/Fd+mSq2c/kMZDRj6lYbE9pchZ6a58tqL+BRV5ttpHfCNfPQGL6Bg8Ts5SuCZBTglrXifFHwqovU1doRIXleO2a5ufN/dqpkbEj5SZm5/b8RoTM7mbf7b8pNZh7xiKSL2t2C/bnpXNpYG1gBUxI6xoqYlzCdnvRMKysZulv/Qemrnr0gePCWMqbH3MddRMyD+2K1Q/jaXaNlTMsLr5seX4EukGdw5ZlNtb3tmXENZoYqWzdlF716UyWBm3b9XMzBsW/WufewXbw1Q/2PNU5u71POKjnexDfZXFNxenMZn31/yVUbpBsrzQb/tTI69gmZWqGjGg1/m8y1gSNWDRRY2+1aBzsluvDqs1wEG31xKt4mxpLzTccraJtcsqCjX6L7gLxZwuhA4I7QLiCyA7duuG9DJDzvnCr3R5UA5pb+fEGNV2jLl8pHKZ7oiFHCdaXNk4+NZ5Kx3IaMqxkOvF+sAPRDJUZsFOF4WVjDDBzDGm51xA7O+qwk7XHRlGnxk27B0ITbkRscTLqyWj5gwP5TLPiPw+ekBH7xBwfuIeaR4Md8BTu663shMSc5t884c7F+v5NDfXNxmAse8cZWHw+sWsUlH5Xj43sSnjpiRii56HIRHY6nEZ9jjeyc0zOA+k0ZbhEL0WK9+AbMq/W94bd3aHsS0onTMJrYtFARHP+liR6OlAqRS0iUQqbeH74gMCtc+3w9XuVUdWeQq+7n+ZptfLlajPJO+dznYDgQgo6alspKh64rZ78dwwF2NxMkYVr8S5e9RjViwb3c4t1hrMdWyHorYSpZpXFKs0Lb+n+w96Rhup0J2hoozgdG6TNkROcVoEF5wSXW2JMBPvBn6y545lvArTlhe9bNqg9AYqFRNAjntv1QtS+X1L4VK2UppRjnrCVADLzfTtIKE7SKH+gfJQnYPLqN6I/IT4DNRFyOoCuhVLXiDczUhWRsdX7hf37bCuLBjr0MWM5Wa7hIAp9oIbbrpb7SuUYA9n4hsczMM+u2U+PtfMm2WFaIdktvnaK6q8USwwtfUS1iTp1kfP8d474894SgA1L/okWKVntKqaCghWDBAuW2YUd1Y8tT3G5H+sdHyAFaNR9KELA2Tj9Npttn6NOPZZJyEIHZNVWu6G1aW0p0Lq1dJyk16veR5LW/WWU9ci41kA47ljTSn0AFsQI1vX+qHLRZxGQbyw7wZ5KFXGqf6V/nVG+vr7/PIBJWHCTzngw73SI/7F/JykZtMNRp9F86QYWARnKcKWZRUdImsuIazZFq3ry7SjFY6Ifv11riVSaB/Kqal3GVrWiz6ZNI489NYDbsYDi8RF0AxBfCZqCUrwLCjBAQrWJ/lbeKrM2I7qIculfvTF4H/WW83ZgKZpqZPd7Wy9Ok4VKyvo5ad4JsQEJ5fMVzkgkKCHAaKfhQbH0D4OSLEFBQtzzI8KSuYh0RzrRCpzeCpZGWmSF4O6sGX4nRJF7SOVMkA9zzuaWierkreWtxndZy9KQ7OCTpS7VF4OCxtx7o6597Bp7TF9D79GQrYvoZ3Cm40bc9+EhhEqWuyjDa6IiDSx7n2EA7OaefeDJDbuOvwYlQDzAHhFjEJCadt2QqSHcpLLEO4ResXa/KJBX ngarvey@talos 2026-12-19"
    ];
  };
  security.sudo.wheelNeedsPassword = false;
}
