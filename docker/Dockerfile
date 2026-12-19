# Ultra-lightweight Linux Desktop + Dev Sandbox for nai
# No preinstalled AI agents (users install Claude Code / Codex / etc. freely into persistent /home/nai)
FROM debian:trixie-slim

ENV DEBIAN_FRONTEND=noninteractive \
    DISPLAY=:99 \
    NAI_WIDTH=1280 \
    NAI_HEIGHT=800 \
    HOME=/home/nai \
    NPM_CONFIG_PREFIX=/home/nai/.local \
    PATH=/home/nai/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    sudo \
    chromium \
    tigervnc-standalone-server \
    openbox \
    tint2 \
    xfce4-terminal \
    pcmanfm \
    xdotool \
    scrot \
    xclip \
    dbus-x11 \
    fonts-dejavu-core \
    fonts-jetbrains-mono \
    fonts-noto-color-emoji \
    arc-theme \
    git \
    curl \
    wget \
    jq \
    ripgrep \
    tmux \
    vim-tiny \
    unzip \
    make \
    nodejs \
    npm \
    python3 \
    && rm -rf /var/lib/apt/lists/* /tmp/* /var/tmp/*

# Create non-root user `nai` with passwordless sudo so user can install anything freely
RUN useradd -m -s /bin/bash nai && \
    echo "nai ALL=(ALL) NOPASSWD:ALL" > /etc/sudoers.d/nai && \
    chmod 0440 /etc/sudoers.d/nai && \
    mkdir -p /data/profile /data/extensions /workspace \
        /etc/nai-skel/.config/openbox \
        /etc/nai-skel/.config/tint2 \
        /etc/nai-skel/.config/gtk-3.0 \
        /etc/nai-skel/.config/xfce4/terminal \
        /etc/nai-skel-light \
        /usr/share/themes/NaiDark/openbox-3 \
        /usr/share/themes/NaiLight/openbox-3 && \
    chown -R nai:nai /data /workspace /home/nai

# Seed skeleton desktop configs (dark + light)
COPY docker/NaiDark/openbox-3/themerc /usr/share/themes/NaiDark/openbox-3/themerc
COPY docker/NaiLight/openbox-3/themerc /usr/share/themes/NaiLight/openbox-3/themerc
COPY docker/openbox-rc.xml /etc/nai-skel/.config/openbox/rc.xml
COPY docker/openbox-menu.xml /etc/nai-skel/.config/openbox/menu.xml
COPY docker/tint2rc /etc/nai-skel/.config/tint2/tint2rc
COPY docker/gtk3-settings.ini /etc/nai-skel/.config/gtk-3.0/settings.ini
COPY docker/terminalrc /etc/nai-skel/.config/xfce4/terminal/terminalrc
COPY docker/tint2rc-light /etc/nai-skel-light/tint2rc
COPY docker/gtk3-settings-light.ini /etc/nai-skel-light/gtk3-settings.ini
COPY docker/terminalrc-light /etc/nai-skel-light/terminalrc
COPY .build/naid-linux /usr/local/bin/naid
RUN chmod +x /usr/local/bin/naid && chmod -R a+rX /etc/nai-skel /etc/nai-skel-light /usr/share/themes/NaiDark /usr/share/themes/NaiLight

USER nai
WORKDIR /home/nai

# 6080: Live Viewer UI + WS-VNC + Control API
# 9222: Proxied Chromium DevTools Protocol (CDP)
EXPOSE 6080 9222

ENTRYPOINT ["/usr/local/bin/naid"]
