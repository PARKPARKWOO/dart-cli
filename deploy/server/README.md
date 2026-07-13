# dart tools server deployment

`opendart`와 `nw`를 Gitea release에서 받아 `/home/wy9295/bin`에 배포하고,
OpenDART 캐시를 매일 동기화·서빙하는 user systemd 구성이다.

## 동작 계약

- `dart-tools-update.timer`가 10분마다 최신 **정식 release**를 확인한다.
- asset은 배열 순서가 아니라 아래의 정확한 이름으로 찾는다.
  - `opendart-linux-amd64` + `opendart-linux-amd64.sha256`
  - `nw-linux-amd64` + `nw-linux-amd64.sha256`
- SHA-256과 `version` 실행을 모두 통과한 파일만 version별 디렉터리에 저장한다.
- `~/bin/opendart`, `~/bin/nw`는 검증된 파일로 향하는 symlink를 원자적으로 바꾼다.
- 같은 tag의 binary가 바뀌면 배포를 거부한다. release asset은 immutable로 취급한다.
- `opendart-sync.timer`는 매일 07:30 Asia/Seoul에 실행하며 `flock`으로 중복 실행을 막는다.
- `opendart-cache.service`는 지정한 LAN 주소의 8091에서 캐시를 읽기 전용 HTTP로 제공한다.

Git push 자체가 아니라 **검증 가능한 release 게시**가 배포 이벤트다. 현재 Gitea에는
Actions runner가 없으므로 release 생성은 기존 릴리스 절차를 유지한다. runner를 설치한
뒤에는 tag 기반 build/release workflow를 별도로 활성화할 수 있다.

새 tag의 Linux asset은 각 저장소에서 다음처럼 만든다. 스크립트는 clean working tree와
HEAD를 가리키는 tag를 강제하고 test, version, checksum을 확인한다.

```bash
# dart-cli
bash deploy/release/build-linux-amd64.sh v0.2.2

# go-naverworks
bash deploy/release/build-linux-amd64.sh v0.1.1
```

생성된 binary와 `.sha256` 두 파일을 같은 Gitea release에 함께 올린다.

## 서버 사전 준비

필수 명령은 `curl`, `python3`, `sha256sum`, `flock`, `systemctl --user`다.
다음 두 비밀 파일은 값이 화면이나 shell history에 남지 않게 서버에서 직접 만든다.

```bash
umask 077
mkdir -p ~/.config/dart-tools
read -rsp 'Gitea read-only token: ' TOKEN; echo
printf '%s\n' "$TOKEN" > ~/.config/dart-tools/gitea-token
unset TOKEN
read -rsp 'OpenDART API key: ' DART_KEY; echo
printf '%s\n' "$DART_KEY" > ~/.opendart_key
unset DART_KEY
chmod 600 ~/.config/dart-tools/gitea-token ~/.opendart_key
```

Gitea token은 repository read 범위만 부여한다. DART 키나 NW credential을 Gitea,
release asset, systemd unit에 넣지 않는다.

## 설치

서버의 checkout에서 다음을 한 번 실행한다.

```bash
cd ~/src/dart-cli
bash deploy/server/install_test.sh
bash deploy/server/install-user-services.sh
sudo loginctl enable-linger "$USER"
```

설치기는 기존 `dart-deploy/sync-run.sh` 또는 `serve-cache.sh` cron 줄이 있으면
crontab을 먼저 백업한 뒤 그 두 줄만 제거한다. 최초 대량 sync는 API quota를 쓰므로
자동으로 시작하지 않는다. 필요할 때 명시적으로 실행한다.

```bash
systemctl --user start opendart-sync.service
```

## 검증

```bash
systemctl --user list-timers --all | grep -E 'dart-tools-update|opendart-sync'
systemctl --user --no-pager status opendart-cache.service
~/bin/opendart version
~/bin/nw version
curl -fsS http://10.10.111.209:8091/state.json
journalctl --user -u dart-tools-update.service -n 50 --no-pager
```

8091은 인증 없는 정적 서버이므로 인터넷이나 불필요한 VLAN에 열지 않는다. 서버 방화벽에서
필요한 사내 대역만 허용한다.

## 수동 rollback

먼저 자동 update timer를 멈춘 뒤 설치된 이전 버전으로 symlink를 되돌린다.

```bash
systemctl --user disable --now dart-tools-update.timer
systemctl --user stop dart-tools-update.service
find ~/.local/lib/dart-tools/opendart -maxdepth 2 -type f -print
ln -s ~/.local/lib/dart-tools/opendart/<이전-tag>/opendart-linux-amd64 ~/bin/.opendart.rollback
mv -f ~/bin/.opendart.rollback ~/bin/opendart
~/bin/opendart version
```

원인을 해결한 뒤 `systemctl --user enable --now dart-tools-update.timer`로 재개한다.
캐시, DART 키, NW 설정은 binary rollback에서 건드리지 않는다.
