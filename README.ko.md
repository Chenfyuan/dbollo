<p align="center">
  <img src="web/public/favicon.svg" width="96" alt="Dbollo logo" />
</p>

<h1 align="center">Dbollo</h1>

<p align="center">
  <b>바이너리 하나, 외부 의존성 없이 밀리초 단위로 푸시하는 분산 설정 센터</b><br/>
  Apollo의 "앱 / 환경 / 클러스터 / 네임스페이스" 모델은 그대로, 더 가벼운 배포와 더 빠른 푸시, 더 안전한 운영 변경
</p>

<p align="center">
  <a href="https://github.com/Chenfyuan/dbollo/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Chenfyuan/dbollo/actions/workflows/ci.yml/badge.svg"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/license-Apache--2.0-blue.svg"></a>
  <img alt="Go" src="https://img.shields.io/badge/Go-1.26+-00ADD8.svg?logo=go&logoColor=white">
  <img alt="Java" src="https://img.shields.io/badge/Java-17+-E76F00.svg">
  <img alt="Python" src="https://img.shields.io/badge/Python-3.10+-3776AB.svg?logo=python&logoColor=white">
  <img alt="Node.js" src="https://img.shields.io/badge/Node.js-20+-339933.svg?logo=node.js&logoColor=white">
  <img alt="Storage" src="https://img.shields.io/badge/storage-SQLite%20%7C%20MySQL%20%7C%20PostgreSQL-4479A1.svg">
  <br/>
  <a href="https://central.sonatype.com/artifact/io.github.chenfyuan.dbollo/dbollo-client"><img alt="Maven Central" src="https://img.shields.io/maven-central/v/io.github.chenfyuan.dbollo/dbollo-client.svg?label=Maven%20Central"></a>
  <a href="https://pypi.org/project/dbollo/"><img alt="PyPI" src="https://img.shields.io/pypi/v/dbollo.svg"></a>
  <a href="https://www.npmjs.com/package/dbollo"><img alt="npm" src="https://img.shields.io/npm/v/dbollo.svg"></a>
  <a href="https://github.com/Chenfyuan/dbollo/pkgs/container/dbollo"><img alt="Docker image" src="https://img.shields.io/badge/image-ghcr.io%2Fchenfyuan%2Fdbollo-2496ED.svg?logo=docker&logoColor=white"></a>
</p>

<p align="center">
  <a href="README.md">English</a> ·
  <a href="README.zh-CN.md">简体中文</a> ·
  <a href="README.ja.md">日本語</a> ·
  <b>한국어</b>
</p>

<p align="center">
  <a href="#빠른-시작">빠른 시작</a> ·
  <a href="#기능">기능</a> ·
  <a href="#설치">설치</a> ·
  <a href="#클라이언트-sdk">클라이언트 SDK</a> ·
  <a href="#dbollo-vs-apollo">Apollo와 비교</a> ·
  <a href="docs/SSO.en.md">싱글 사인온(영어)</a> ·
  <a href="docs/DESIGN.md">설계 문서(중국어)</a>
</p>

---

Dbollo(大菠萝, "큰 파인애플"이라는 뜻)는 마이크로서비스를 위한 설정 센터입니다. [Apollo](https://github.com/apolloconfig/apollo)에서 널리 검증된 4단계 모델과 "초안 → 게시" 흐름을 이어받으면서, 운영에서 자주 문제가 되는 부분, 즉 배포해야 할 구성 요소가 많고, 데이터베이스 폴링에 의존하는 푸시와, 약한 그레이 릴리스와 검증 기능을 다시 설계했습니다.

- 🍍 **파일 하나로 배포**: Go로 작성했고 SQLite와 웹 콘솔을 내장합니다. 프로세스 하나로 모든 환경을 관리합니다. JVM도 Eureka도 필요 없고, 기본 설정에서는 MySQL도 필요 없습니다.
- ⚡ **밀리초 단위 푸시**: 게시 이벤트를 프로세스 안에서 Server-Sent Events(SSE)로 구독자에게 바로 전달하며, 데이터베이스를 스캔하지 않습니다. 2,000개 연결이 동시에 구독할 때 모두에게 도달하는 p99는 약 22 ms입니다.
- 🛡️ **더 안전한 운영 변경**: 게시 전 JSON Schema 검증, 비율 / IP / 라벨 기반 그레이 릴리스, 2인 승인, 릴리스 윈도와 변경 동결, 임의 버전으로 롤백, 민감한 설정의 암호화.
- 🧩 **고가용성은 필요할 때**: 같은 바이너리를 MySQL이나 PostgreSQL에 연결하면 여러 레플리카로 동작합니다. 레플리카끼리는 직접 통신하지 않으므로 레지스트리나 메시지 큐가 필요 없습니다.

![콘솔 개요](docs/screenshots/02-dashboard.png)

> 콘솔 UI는 현재 중국어 간체로만 제공됩니다.

## 목차

- [왜 Dbollo인가](#왜-dbollo인가)
- [기능](#기능)
- [아키텍처](#아키텍처)
- [빠른 시작](#빠른-시작)
- [설치](#설치)
- [스크린샷](#스크린샷)
- [핵심 개념](#핵심-개념)
- [클라이언트 SDK](#클라이언트-sdk)
- [설정 항목](#설정-항목)
- [운영](#운영)
- [성능](#성능)
- [Dbollo vs Apollo](#dbollo-vs-apollo)
- [Apollo에서 마이그레이션](#apollo에서-마이그레이션)
- [테스트](#테스트)
- [디렉터리 구조](#디렉터리-구조)
- [자주 묻는 질문](#자주-묻는-질문)
- [현황과 로드맵](#현황과-로드맵)
- [기여하기](#기여하기)
- [보안](#보안)
- [라이선스와 감사의 말](#라이선스와-감사의-말)
- [Star History](#star-history)

## 왜 Dbollo인가

Apollo는 중국에서 가장 널리 쓰이는 설정 센터 중 하나이고 모델도 잘 설계되어 있지만, 운영하다 보면 다음과 같은 문제를 자주 겪습니다(자세한 분석은 중국어 [설계 문서](docs/DESIGN.md#1-apollo-分析) 참고).

| 문제 | Apollo의 현재 방식 | Dbollo의 접근 |
| --- | --- | --- |
| 무거운 배포 | 환경마다 Config Service, Admin Service, Meta Server, Eureka, Portal. 4개 환경이면 데이터베이스가 최소 5개 | 바이너리 하나로 모든 환경. 기본은 내장 SQLite |
| 푸시 지연 | `ReleaseMessageScanner`가 기본 1초마다 데이터베이스를 스캔하므로 지연의 하한이 초 단위 | 프로세스 내 이벤트로 구독자를 밀리초 안에 깨움. 레플리카 사이는 데이터베이스 이벤트 테이블로 약 30 ms |
| 게시 시 안전장치 부족 | 형식이 파싱되는지만 확인 | JSON Schema로 타입, 범위, 필수 키를 검증. 잘못된 내용은 게시할 수 없음 |
| 거친 그레이 릴리스 | IP, 라벨, AppId 완전 일치 | 안정적인 비율 버킷 + IP / CIDR + 인스턴스 라벨 |
| 민감한 설정 | 평문으로 저장하고 표시 | AES-256-GCM 암호화 저장, 콘솔에서 마스킹, 조회 감사, 토큰으로 읽기 |
| 릴리스 시점 관리 | 예약 게시, 릴리스 윈도, 변경 동결이 없음 | 세 가지 모두 제공하며, 기록이 남는 긴급 게시도 가능 |

## 기능

**안전한 릴리스**

- **초안과 diff**: 운영에 영향을 주지 않고 초안을 편집하고, 게시 전에 운영 버전과의 차이를 확인합니다.
- **게시 전 검증**: 네임스페이스마다 JSON Schema를 설정할 수 있으며, 타입, 범위, 필수 키가 맞지 않으면 게시할 수 없습니다.
- **그레이 릴리스**: 인스턴스 비율(안정 버킷), IP / CIDR, 인스턴스 라벨로 대상을 고르고, 클릭 한 번으로 전체 적용하거나 중단합니다. 그레이 중에 전체 게시할 수도 있으며, 그레이를 끝낼지 유지할지 선택할 수 있습니다.
- **지표 게이트와 자동 롤아웃**: 그레이 중 Prometheus 지표나 Alertmanager 알림으로 판정해 나빠지면 자동으로 취소합니다. 1% → 10% → 50% → 100%처럼 단계적으로 넓히고, 단계마다 게이트를 통과해야 다음으로 넘어갑니다. 모니터링이 끊겨도 일시 중지만 하고 잘못 되돌리지 않습니다([설명](docs/GATES.en.md), 영어).
- **2인 승인**: 켜면 게시가 신청으로 바뀌고 다른 사람이 승인해야 합니다. 자기 승인은 금지되고, 초안이 바뀌면 신청은 자동으로 무효가 됩니다.
- **임의 버전으로 롤백**: 기록을 덮어쓰지 않고 새 버전으로 롤백합니다. 임의의 두 버전을 비교할 수 있습니다.
- **릴리스 관리**: 예약 게시, 환경별 릴리스 윈도(자정을 넘는 구간과 시간대 지원), 앱 단위 / 전체 변경 동결. 윈도 밖이나 동결 중에도 소유자는 사유를 적고 긴급 게시할 수 있으며, 기록이 남습니다.

**설정 모델**

- **여러 형식**: properties, JSON, YAML, 일반 텍스트. 표 편집과 텍스트 편집을 언제든 전환할 수 있습니다.
- **공개 네임스페이스**: 한 앱이 공개한 네임스페이스를 다른 앱이 연결해 상속하고, 앱 / 환경 / 클러스터마다 일부를 덮어쓸 수 있습니다. JSON / YAML은 깊이 병합되며, 병합 결과도 공개한 쪽의 Schema로 검증합니다.
- **클러스터 대체**: 게시되지 않은 클러스터는 `default` 클러스터의 설정을 사용합니다.
- **환경 비교와 동기화**: 두 환경이나 클러스터를 키 단위로 비교하고, 고른 키를 대상 초안에 복사합니다.
- **전체 검색**: 앱과 환경을 가로질러 키와 값을 검색합니다.

**실시간 푸시와 클라이언트**

- **SSE 푸시**: 밀리초 단위로 전달하며, Apollo 방식의 롱 폴링도 지원합니다. ETag 캐시로 변경이 없으면 304를 반환합니다.
- **공식 SDK 4종**: Go, Java(Spring Boot Starter 포함), Python(동기 + asyncio), Node.js(TypeScript). 모두 서드파티 런타임 의존성이 없습니다.
- **로컬 캐시 대체**: 서버가 내려가 있어도 앱은 캐시로 시작하고, 서버가 돌아오면 자동으로 다시 연결합니다. 캐시 파일 형식은 SDK 간에 같습니다.
- **Spring Boot 핫 리로드**: 게시 후 `@Value`와 `@ConfigurationProperties`가 자동으로 갱신됩니다. Spring Boot 3 / 4를 지원합니다.

**보안과 감사**

- **민감한 설정 암호화**: AES-256-GCM, 콘솔에서 마스킹, 조회 시 감사 기록. 봉투 암호화로 데이터 키는 버전이 있고 온라인으로 교체할 수 있으며, 마스터 키는 HashiCorp Vault나 AWS KMS에 둘 수 있고 오프라인 복구 키도 추가할 수 있다([키 관리](docs/KEYS.en.md), 영어).
- **환경별 권한**: 관리자 + 앱별 소유자 / 편집자 / 조회자이며, 소유자가 환경마다 조정할 수 있습니다. PRO 같은 보호 환경에서는 소유자가 권한을 주기 전까지 편집자도 조회만 할 수 있습니다.
- **계정 관리**: 관리자는 계정 비활성화·삭제·잠금 해제와 비밀번호 초기화를 할 수 있습니다. 비밀번호를 연속으로 틀리면 잠시 잠깁니다. 기본 비밀번호는 없고, 첫 관리자는 일회용 비밀번호를 받습니다.
- **액세스 토큰**: 클라이언트, Open API 읽기, Open API 읽기·쓰기 3종이며 한 환경으로 제한할 수 있습니다. 검색, 변경 이력, 승인 요청에서도 그 환경만 보입니다.
- **싱글 사인온**: OIDC / OAuth 2.0, CAS, LDAP / Active Directory. 첫 로그인 때 계정을 자동으로 만들고, 그룹을 관리자와 앱 역할에 연결합니다. 비밀번호 로그인은 관리자 전용 비상 통로로 남길 수 있습니다([가이드](docs/SSO.en.md), 영어).
- **감사 로그**: 모든 쓰기 작업을 기록합니다.
- **신뢰할 수 있는 Webhook**: HMAC-SHA256 서명, 변경과 같은 트랜잭션에 저장, 실패 시 최대 7회 자동 재시도. 콘솔에서 전송 기록을 확인하고 수동으로 재시도할 수 있습니다.

**운영과 고가용성**

- **설정이 필요 없는 단일 노드**: 기본은 SQLite.
- **여러 레플리카로 고가용성**: MySQL 8 또는 PostgreSQL 13+를 쓰고, 로드 밸런서 뒤에 여러 레플리카를 둡니다. 데이터베이스 리스로 리더를 뽑아 예약 게시와 정리 작업을 맡기며, 리더가 죽으면 다른 레플리카가 이어받습니다.
- **관측성**: `/metrics`의 Prometheus 메트릭, `/livez`, `/readyz` 프로브. 콘솔에서 온라인 인스턴스와 사용 중인 버전을 볼 수 있습니다.
- **내보내기와 가져오기**: 앱·환경 단위로 설정을 파일로 내보내고 같은 인스턴스나 다른 인스턴스로 가져옵니다. 실수로 삭제한 앱 복구, 클러스터 이전, 재해 복구에 씁니다. 시크릿 값은 기본적으로 빠지며 패스프레이즈로 암호화해 내보낼 수 있습니다. 가져오기는 미리 확인할 수 있고 승인과 동결 규칙에 따라 배포합니다([가이드](docs/BACKUP.en.md)).
- **배포 예제**: Docker, 3개 레플리카 docker-compose, Kubernetes 매니페스트.

## 아키텍처

```mermaid
flowchart LR
  subgraph Clients[업무 애플리케이션]
    SDK[Go / Java / Python / Node.js SDK<br/>SSE + 로컬 캐시]
    HTTP[모든 언어<br/>HTTP 조회 / 롱 폴링]
    CI[CI / 스크립트<br/>Open API]
  end
  subgraph Dbollo[dbollo 프로세스]
    UI[웹 콘솔<br/>React, 바이너리에 내장]
    API[관리 API / Open API<br/>/api/*]
    CAPI[클라이언트 API<br/>/v1/*]
    Core[도메인 서비스<br/>게시 / 그레이 / 승인 / 관리 / 권한]
    Hub[푸시 허브<br/>프로세스 내 pub/sub]
  end
  DB[(기본 SQLite<br/>또는 MySQL / PostgreSQL)]
  WH[Webhook 수신 측]
  Prom[Prometheus]

  UI --> API --> Core
  CI --> API
  SDK --> CAPI
  HTTP --> CAPI
  CAPI --> Core --> DB
  Core -- 게시 이벤트 --> Hub -- SSE / 롱 폴링 깨우기 --> CAPI
  Core -- 아웃박스 + HMAC 서명 --> WH
  Prom --> CAPI
```

여러 레플리카 구성에서는 모든 레플리카가 같은 바이너리, 같은 데이터베이스, 같은 마스터 키로 동작합니다.

```mermaid
flowchart LR
  C[앱의 SDK] --> LB[로드 밸런서<br/>Nginx / Ingress]
  LB --> N1[dbollo 레플리카 1]
  LB --> N2[dbollo 레플리카 2]
  LB --> N3[dbollo 레플리카 3]
  N1 & N2 & N3 --> DB[(MySQL / PostgreSQL)]
```

게시를 처리한 레플리카가 이벤트 행을 쓰고, 다른 레플리카는 100 ms마다 새 이벤트를 읽어 자기 구독자를 깨웁니다. 예약 게시와 정리 작업은 데이터베이스 리스로 뽑힌 리더가 실행합니다. 자세한 내용은 [설계 문서 · 고가용성](docs/DESIGN.md#11-高可用)(중국어)을 참고하세요.

## 빠른 시작

Go 1.26+와 Node.js 20+가 필요합니다.

```bash
git clone https://github.com/Chenfyuan/dbollo.git
cd dbollo
make build              # 콘솔을 빌드한 뒤 bin/dbollo를 컴파일
./bin/dbollo -demo      # 데모 데이터와 함께 시작
```

<http://localhost:8080>을 열고 `admin` / `admin123`으로 로그인합니다.

`-demo`는 빈 데이터베이스에 예제 앱 3개(주문 서비스, 결제 게이트웨이, 상품 검색)를 넣습니다. 게시 기록, 진행 중인 그레이 릴리스, 승인 대기 신청, 공개 네임스페이스 `common.redis`, 릴리스 윈도, 동결, 예약 게시가 들어 있습니다. 데모 사용자 `lihua`와 `wangfang`의 비밀번호는 모두 `demo1234`입니다.

다른 터미널에서 구독하고 콘솔에서 값을 바꿔 게시하면 푸시가 도착하는 것을 볼 수 있습니다.

```bash
curl -N "http://localhost:8080/v1/watch?app=order-service&env=PRO&ns=application:0"
```

## 설치

### 릴리스 아카이브

```bash
make dist        # linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64를 dist/에 크로스 컴파일
```

압축을 풀고 `./dbollo`를 실행합니다. 빌드된 압축 파일은 각 [GitHub Release](https://github.com/Chenfyuan/dbollo/releases)에 첨부됩니다. `main`에 push할 때마다 Release 워크플로도 빌드하며, 해당 실행의 Artifacts에서 받을 수 있습니다.

### Docker

1.2.0부터 릴리스마다 linux/amd64와 linux/arm64 이미지를 GitHub Container Registry에 공개합니다. root가 아닌 사용자로 실행되며 크기는 약 38 MB입니다.

```bash
docker run -d --name dbollo -p 8080:8080 -v dbollo-data:/data \
  -e DBOLLO_ADMIN_PASSWORD='강한-비밀번호로-바꾸세요' ghcr.io/chenfyuan/dbollo:1.4.0
```

태그는 `1.4.0`(정확한 버전), `1.4`(해당 마이너 버전의 최신 패치), `latest`입니다. 직접 빌드하려면 멀티 스테이지 [Dockerfile](Dockerfile)을 쓰세요.

```bash
docker build -t dbollo .
```

### Docker Compose로 레플리카 3개

[deploy/compose](deploy/compose/docker-compose.yml)는 PostgreSQL + 레플리카 3개 + Nginx 구성입니다.

```bash
cd deploy/compose
export DBOLLO_MASTER_KEY=$(openssl rand -hex 32)   # 반드시 보관하세요. 민감한 설정은 이 키로 암호화됩니다
docker compose up -d --build
docker compose logs dbollo-1 dbollo-2 dbollo-3 | grep -A3 one-time   # admin의 일회용 비밀번호
# http://localhost:8080을 열고 admin으로 로그인한 뒤 자신의 비밀번호를 정하세요
```

MySQL 8.0.13+를 쓰려면 `db` 서비스를 바꾸고 `DBOLLO_DB`를 `mysql://dbollo:dbollo@db:3306/dbollo`로 설정합니다.

### Kubernetes

[deploy/kubernetes/dbollo.yaml](deploy/kubernetes/dbollo.yaml)에는 레플리카 3개 Deployment, Service, PodDisruptionBudget, Ingress(SSE를 위해 프록시 버퍼링 끔)가 들어 있습니다. 데이터베이스는 기존 MySQL이나 PostgreSQL을 사용합니다.

```bash
kubectl create namespace dbollo
kubectl -n dbollo create secret generic dbollo \
  --from-literal=master-key=$(openssl rand -hex 32) \
  --from-literal=db='postgres://dbollo:PASSWORD@postgres.example:5432/dbollo?sslmode=require' \
  --from-literal=admin-password='강력한 비밀번호'   # 선택. 설정하지 않으면 일회용 비밀번호가 Pod 로그에 출력됩니다
# 매니페스트는 ghcr.io/chenfyuan/dbollo를 씁니다. 클러스터에서 ghcr.io에 접근할 수 없으면 image를 사내 레지스트리로 바꾸세요
kubectl -n dbollo apply -f deploy/kubernetes/dbollo.yaml
```

> 이 매니페스트는 단일 노드 k3s(Kubernetes 1.34)에 그대로 배포해 실측했습니다. Pod 삭제, 프로세스 강제 종료, 레플리카 멈춤, 롤링 업데이트 때 모두 클라이언트가 자동으로 다른 레플리카로 옮겨 갔고 설정도 최종적으로 일치했습니다. 결과는 [배포 실측 보고서](docs/DEPLOY-TEST.en.md)에 있습니다. 여러 노드, Ingress, 클라우드 로드 밸런서는 아직 테스트하지 않았으니 사용하기 전에 여러분의 클러스터에 맞는지 확인하세요.

### 직접 여러 레플리카 구성

모든 레플리카에 같은 `DBOLLO_DB`와 `DBOLLO_MASTER_KEY`를 주고 로드 밸런서 뒤에 둡니다.

```bash
export DBOLLO_DB='postgres://dbollo:PASSWORD@db.internal:5432/dbollo'   # 또는 mysql://dbollo:PASSWORD@db.internal:3306/dbollo
export DBOLLO_MASTER_KEY=$(openssl rand -hex 32)                         # 모든 레플리카에서 같아야 함
./bin/dbollo -node-id dbollo-1                                            # 머신마다 하나씩 실행
```

관리자는 `GET /api/cluster`로 각 레플리카의 상태와 현재 리더를 볼 수 있습니다.

### 운영 투입 체크리스트

- [ ] `DBOLLO_ADMIN_PASSWORD`를 설정하거나, 첫 시작 로그의 일회용 비밀번호로 로그인해 자신의 비밀번호를 정한다
- [ ] 운영 환경을 보호 환경으로 지정하고, 운영을 실제로 바꾸는 사람에게만 편집 권한을 준다
- [ ] 싱글 사인온을 쓸 때는 [인증 설정](docs/SSO.en.md)에서 `publicUrl`(OIDC, OAuth2, CAS에서는 필수)과 `passwordLogin: admins`를 설정하고, `admin`을 비상 통로로 남긴다
- [ ] 마스터 키(`master.key` 파일 또는 `DBOLLO_MASTER_KEY`)를 백업하거나 `-kms`로 Vault / AWS KMS에 둔다. `-recovery-public-key`로 오프라인 복구 키도 추가한다. 둘 다 없으면 암호화된 민감한 설정을 복호화할 수 없다([키 관리](docs/KEYS.en.md))
- [ ] 리버스 프록시에서 `/v1/watch`의 버퍼링을 끄고(Nginx: `proxy_buffering off;`), 읽기 타임아웃을 서버의 20초 하트비트보다 길게 한다
- [ ] PRO 같은 보호 환경에서 게시 승인을 켜고, 필요하면 릴리스 윈도를 설정한다
- [ ] Prometheus로 `/metrics`를 수집하고, 로드 밸런서 헬스 체크에 `/readyz`(Kubernetes liveness는 `/livez`)를 쓰고 `dbollo_db_up`에 알림을 건다
- [ ] 고가용성이 필요하면 MySQL / PostgreSQL을 쓰고, 데이터베이스 자체도 복제나 관리형 서비스로 이중화한다

### 콘솔 개발

```bash
./bin/dbollo -demo                 # 백엔드는 :8080
cd web && npm ci && npm run dev    # Vite 개발 서버. /api와 /v1을 프록시
```

## 스크린샷

| 설정 편집(초안, diff, 민감한 값 마스킹) | 게시 기록(임의 버전으로 롤백) |
| --- | --- |
| ![설정](docs/screenshots/03-namespace-items.png) | ![기록](docs/screenshots/04-history.png) |

| 그레이 릴리스(비율 + 라벨) | 온라인 인스턴스 |
| --- | --- |
| ![그레이](docs/screenshots/05-gray.png) | ![인스턴스](docs/screenshots/06-instances.png) |

| 환경 비교와 동기화 | 게시 승인 |
| --- | --- |
| ![비교](docs/screenshots/09-compare.png) | ![승인](docs/screenshots/08-requests.png) |

| 릴리스 관리 (변경 동결, 예약 릴리스) | 다크 테마 |
| --- | --- |
| ![릴리스 관리](docs/screenshots/13-release-controls.png) | ![다크 테마](docs/screenshots/03-namespace-items-dark.png) |

| 사용자와 계정 상태 | 환경별 권한 |
| --- | --- |
| ![사용자와 계정 상태](docs/screenshots/17-users.png) | ![환경별 권한](docs/screenshots/18-env-permissions.png) |

나머지는 [docs/screenshots](docs/screenshots)에 있습니다 (공개 네임스페이스, 앱 설정, 계정 설정, Webhook 전송 기록 등).

## 핵심 개념

```
앱 (App)
 └─ 환경 (Env): DEV / FAT / UAT / PRO. 추가 가능, 보호 환경으로 지정 가능
     └─ 클러스터 (Cluster): default, shanghai 등. 게시되지 않으면 default로 대체
         └─ 네임스페이스 (Namespace): application, risk-rules 등
             ├─ 초안: 언제든 편집 가능, 운영에 영향 없음
             ├─ 릴리스: 게시할 때마다 변경할 수 없는 버전을 생성
             ├─ 그레이: 운영 버전과 함께 존재하며, 규칙에 맞는 일부 인스턴스에 적용
             └─ 공개 / 연결: 다른 앱이 공개 네임스페이스를 연결하고 덮어쓴 부분만 보관
```

일반적인 변경 흐름은 **초안 편집 → diff 확인 → 게시(그레이나 예약은 선택) → 관찰 → 전체 적용 또는 롤백**입니다. 승인이 필요한 네임스페이스에서는 게시가 "신청 → 다른 소유자가 승인"으로 바뀝니다. 릴리스 윈도나 동결이 설정된 환경에서는 윈도 밖이나 동결 중의 게시(롤백과 그레이 전체 적용 포함)가 막히지만, 소유자는 사유를 적고 긴급 게시할 수 있습니다.

### 사용자와 권한

| 누가 | 할 수 있는 일 |
| --- | --- |
| 관리자 | 모든 앱의 모든 작업. 사용자와 환경 관리 |
| 앱 소유자 | 앱의 모든 환경에서 모든 작업: 멤버, 네임스페이스, 토큰, 승인, 릴리스 관리 |
| 앱 편집자 | 보호 환경이 아닌 곳에서 초안 편집과 릴리스 |
| 앱 조회자 | 설정과 이력 조회. 민감한 값은 가려진 채로 |

**보호 환경**(기본은 PRO)에서는 앱 편집자도 조회만 할 수 있습니다. 소유자가 "앱 설정 → 멤버와 권한"의 "조정"에서 그 환경의 편집 권한을 따로 줄 수 있습니다. 환경별 권한은 그 환경에서 앱 역할을 대신하므로, 반대로 UAT에서 편집자를 조회만 하게 하거나 DEV에서 조회자에게 편집을 허용할 수도 있습니다. 어떤 환경을 보호할지는 관리자가 "사용자와 환경"에서 정합니다.

계정:

- **첫 시작**: `DBOLLO_ADMIN_PASSWORD`를 설정하지 않으면 `admin`의 일회용 비밀번호가 서버 로그에 출력되고, 첫 로그인 때 자신의 비밀번호로 바꿔야 합니다. `admin123`은 `-demo`에서만 씁니다.
- **비활성화**: 즉시 모든 곳에서 로그아웃되고 다시 로그인할 수 없습니다. 멤버 정보는 남아 있어 다시 활성화하면 그대로 돌아옵니다.
- **삭제**: 즉시 로그아웃되고 모든 앱에서 빠집니다. 감사 로그, 릴리스, 승인 기록에는 이름이 남고, 그 사용자 이름은 다른 사람에게 줄 수 없습니다. 앱의 유일한 소유자라면 먼저 넘겨야 합니다.
- **비밀번호 초기화**: 관리자가 직접 정하거나 자동 생성(한 번만 표시)하고, 다음 로그인 때 변경하도록 할 수 있습니다. 잠금도 풀리고 기존 로그인은 끝납니다.
- **잠금**: 비밀번호를 연속 5번 틀리면 15분 동안 잠깁니다(`DBOLLO_LOGIN_MAX_FAILURES`, `DBOLLO_LOGIN_LOCK_MINUTES`). 관리자는 일찍 풀 수 있습니다. 각 레플리카는 여러 계정에 계속 실패하는 주소도 제한합니다.
- **마지막 관리자 비밀번호를 잃어버렸다면**: 데이터베이스에 접근할 수 있는 곳에서 `dbollo reset-password -user admin`(서버와 같은 `-data` 또는 `-db`)을 실행하세요. 일회용 비밀번호를 출력하고 계정을 활성화·잠금 해제합니다.

### 공개 네임스페이스

앱 A가 네임스페이스를 공개로 지정하고(이름은 전체에서 고유하므로 `common.redis`처럼 접두사를 붙이는 것을 권장), 앱 B가 콘솔에서 연결하면:

- B의 클라이언트는 평소처럼 `common.redis`를 구독하고, **공개 설정에 B의 덮어쓰기를 병합한 결과**를 받습니다. SDK를 바꿀 필요가 없습니다.
- 병합 규칙: properties는 키 단위로 덮어쓰기. JSON / YAML은 객체를 재귀적으로 병합하고, 배열과 스칼라는 통째로 교체. text는 덮어쓰기가 있으면 전체를 교체.
- A가 `common.redis`를 게시하면 연결한 모든 앱의 클라이언트에 푸시됩니다. B가 자기 덮어쓰기를 게시하면 B에만 영향을 줍니다.
- 그레이 릴리스도 적용됩니다. A가 공개 설정을 그레이 게시하면, B의 인스턴스는 A의 그레이 규칙으로 판정됩니다.
- 공개 네임스페이스의 JSON Schema는 병합 결과도 검증하므로, B가 규칙을 어기는 덮어쓰기를 게시할 수 없습니다.
- 연결이 남아 있는 공개 네임스페이스는 삭제할 수도, 일반 네임스페이스로 되돌릴 수도 없습니다.

### 릴리스 관리

| 기능 | 설명 |
| --- | --- |
| 예약 게시 | 10초 뒤부터 90일 안의 시각을 지정. 게시되는 것은 예약할 때 확정한 변경이며, 이후 초안 편집은 영향을 주지 않습니다. 예정 시각 전에 누군가 게시하면, 남의 변경을 덮어쓰지 않도록 예약은 자동으로 무효가 됩니다. 승인이 필요한 네임스페이스에서는 승인 후 신청한 시각에 게시됩니다 |
| 릴리스 윈도 | 소유자가 환경마다 게시할 수 있는 요일과 시간대를 설정. 자정을 넘는 구간(금 22:00 ~ 토 02:00 등)과 시간대를 지원합니다(기본 `Asia/Shanghai`, `DBOLLO_TZ`로 변경 가능) |
| 변경 동결 | 소유자는 자기 앱을 동결할 수 있고(환경 제한 가능), 관리자는 전체 동결을 설정할 수 있습니다. 동결 중에는 예약 게시도 실행되지 않습니다 |
| 긴급 게시 | 윈도 밖이나 앱 동결 중에도 소유자는 사유를 적으면 게시할 수 있습니다. 전체 동결 중 긴급 게시는 관리자만 가능합니다. 사유는 게시 메모와 감사 로그에 남습니다 |
| 그레이 중 전체 게시 | 그레이 진행 중에 전체 게시나 롤백을 할 때 "그레이 종료"(모든 인스턴스가 새 내용) 또는 "그레이 유지"(그레이 대상은 그레이 버전 그대로)를 선택합니다 |

콘솔 왼쪽 "릴리스 관리" 페이지에 모든 동결과 예약 게시가 모여 있습니다. 릴리스 윈도는 "앱 설정 → 릴리스 관리"에서 설정합니다.

## 클라이언트 SDK

| SDK | 런타임 | 설치 | 특징 | 문서 |
| --- | --- | --- | --- | --- |
| Go | Go 1.26+ | `go get` | 변경 콜백, 로컬 캐시, 재연결 대기 상한 설정 | 아래 참고 |
| Java | Java 17+ | Maven Central: `io.github.chenfyuan.dbollo:dbollo-client` | 의존성 없음. SSE가 안 되면 롱 폴링으로 자동 전환 | [sdk/java](sdk/java/README.md) |
| Spring Boot | Spring Boot 3 / 4 | Maven Central: `io.github.chenfyuan.dbollo:dbollo-spring-boot-starter` | `@Value`와 `@ConfigurationProperties` 핫 리로드 | [sdk/java](sdk/java/README.md#spring-boot) |
| Python | Python 3.10+ | `pip install dbollo` | 동기 + asyncio, YAML / JSON 평탄화 | [sdk/python](sdk/python/README.md) |
| Node.js | Node.js 20+ | `npm install dbollo` | TypeScript, ESM + CommonJS, `for await` | [sdk/node](sdk/node/README.md) |

모든 SDK가 SSE 푸시, 변경 콜백, 그레이 라벨, 액세스 토큰, 로컬 캐시 대체를 지원합니다. 각 SDK의 README는 중국어입니다.

**새로 만든 앱은 기본적으로 클라이언트에 토큰을 요구합니다.** 콘솔의 "앱 설정 → 액세스 토큰"에서 client 범위의 토큰을 만들고 환경 변수 `DBOLLO_TOKEN`으로 SDK에 전달하세요. 토큰이 없는 요청은 401을 받습니다. 기존 앱의 설정은 업그레이드 후에도 그대로입니다. 세 가지 모드(enforce / warn / off)와 기존 앱 전환 절차는 [클라이언트 인증 가이드(영어)](docs/CLIENT-AUTH.en.md)를 참고하세요.

### Go

```bash
go get github.com/Chenfyuan/dbollo/server/sdk/dbollo
```

```go
client, err := dbollo.New(dbollo.Options{
    Server:     "http://dbollo.internal:8080",
    App:        "order-service",
    Env:        "PRO",
    Namespaces: []string{"application", "risk-rules"},
    Token:      os.Getenv("DBOLLO_TOKEN"), // 민감한 설정을 읽거나, 앱이 클라이언트 인증을 요구할 때
    Labels:     []string{"canary"},         // 선택. 라벨 기반 그레이 릴리스에 참여
    CacheDir:   "/var/cache/dbollo",        // 서버에 닿지 않을 때 쓰는 로컬 캐시
    MaxBackoff: 30 * time.Second,           // 재연결 대기 상한(기본 30초). 연결되면 초기화
    IdleTimeout: 70 * time.Second,          // 이벤트 스트림이 이 시간 동안 조용하면 재연결(기본 70초, 서버는 20초마다 하트비트). 멈춘 레플리카에 붙잡히지 않도록
    RefreshInterval: 5 * time.Minute,       // 주기적인 재조회(기본 5분, 음수면 끔). 알림을 놓쳐도 따라잡음
})
if err != nil {
    log.Fatal(err)
}
defer client.Close()

port := client.Get("application", "server.port")
rules := client.Content("risk-rules") // json / yaml / text 네임스페이스는 원문을 가져옴

client.OnChange(func(e dbollo.ChangeEvent) {
    log.Printf("네임스페이스 %s가 v%d로 갱신: %v", e.Namespace, e.Version, e.Changes)
})
```

### Java

순수 Java 클라이언트이며 서드파티 의존성이 없습니다.

```xml
<dependency>
  <groupId>io.github.chenfyuan.dbollo</groupId>
  <artifactId>dbollo-client</artifactId>
  <version>1.4.0</version>
</dependency>
```

```java
DbolloClient client = DbolloClient.start(DbolloOptions.builder()
        .server("http://dbollo.internal:8080")
        .app("order-service")
        .env("PRO")
        .namespaces("application", "risk-rules")
        .token(System.getenv("DBOLLO_TOKEN"))
        .cacheDir(Path.of("/var/cache/dbollo"))
        .build());

int poolSize = client.getInt("application", "pool.size", 10);
String rules = client.getContent("risk-rules");
client.addChangeListener(e -> log.info("{}가 v{}로 갱신: {}", e.namespace(), e.version(), e.changedKeys()));
```

### Spring Boot

`dbollo-spring-boot-starter`를 추가하고 몇 줄만 설정하면 됩니다.

```yaml
spring.application.name: order-service
dbollo:
  server: http://dbollo.internal:8080
  env: PRO
  namespaces: application, risk-rules   # YAML / JSON 네임스페이스는 risk.limits.qps 같은 키로 평탄화
  token: ${DBOLLO_TOKEN:}
```

`@Value("${payment.timeout}")` 필드와 setter, JavaBean 방식의 `@ConfigurationProperties`는 게시 후 자동으로 갱신되며, 업무 코드에서 받을 수 있는 `DbolloConfigChangedEvent`가 발행됩니다. 생성자로 주입된 값은 시작할 때 한 번만 설정되고 핫 리로드되지 않습니다.

### Python

서드파티 의존성이 없고(PyYAML은 선택), 동기 클라이언트와 asyncio 클라이언트를 모두 제공합니다.

```python
from dbollo import DbolloClient

client = DbolloClient.start(
    server="http://dbollo.internal:8080",
    app="order-service",
    env="PRO",
    namespaces=["application", "risk-rules"],
    token=os.environ.get("DBOLLO_TOKEN"),
    cache_dir="/var/cache/dbollo",
)

pool_size = client.get_int("application", "pool.size", 10)
limits = client.flatten("risk-rules")       # YAML / JSON을 {"limits.qps": "100"}로 평탄화

@client.on_change("application")
def on_change(e):
    log.info("%s가 v%d로 갱신: %s", e.namespace, e.version, e.changed_keys)
```

### Node.js

TypeScript로 작성했고 런타임 의존성이 없습니다(내장 `fetch` 사용). ESM과 CommonJS를 모두 제공합니다.

```ts
import { DbolloClient } from 'dbollo';

const client = await DbolloClient.start({
  server: 'http://dbollo.internal:8080',
  app: 'order-service',
  env: 'PRO',
  namespaces: ['application', 'risk-rules'],
  token: process.env.DBOLLO_TOKEN,
  cacheDir: '/var/cache/dbollo',
});

const poolSize = client.getInt('application', 'pool.size', 10);
client.onChange((e) => console.log(`${e.namespace}가 v${e.version}로 갱신`, e.changedKeys));
for await (const e of client.changes('risk-rules')) reloadRules(client.getDocument('risk-rules'));
```

### HTTP(모든 언어)

```bash
# 설정을 JSON으로 가져오기. If-None-Match 지원
curl -s http://localhost:8080/v1/configs/order-service/PRO/default/application

# 원문 가져오기: properties / json / yaml / text
curl -s http://localhost:8080/v1/configs/order-service/PRO/default/application/raw

# SSE로 구독(권장). ns는 "이름:알고 있는 릴리스 ID", 여러 개는 쉼표로 구분
curl -N "http://localhost:8080/v1/watch?app=order-service&env=PRO&ns=application:0"

# 롱 폴링으로 구독
curl -s "http://localhost:8080/v1/notifications?app=order-service&env=PRO&ns=application:0&timeout=60"
```

클라이언트는 쿼리 파라미터 `instance`(인스턴스 ID), `ip`, `labels`로 그레이 릴리스에 참여합니다. 토큰은 `Authorization: Bearer dbk_...` 또는 `?token=`으로 전달합니다.

공개 네임스페이스를 연결한 경우 반환되는 `configurations`는 이미 병합된 결과입니다. `releaseId`는 공개한 쪽과 자기 앱 쪽 버전으로 계산한 복합 ID여서 어느 쪽이 게시해도 바뀝니다. 각 계층의 버전을 알려 주는 `layers` 필드도 붙습니다. `releaseId`의 변화만 보는 클라이언트는 바꿀 필요가 없습니다.

### Open API(CI / 스크립트)

"앱 설정 → 액세스 토큰"에서 "Open API 읽기·쓰기와 게시" 권한을 가진 토큰을 만듭니다.

```bash
TOKEN=dbk_xxx
BASE=http://localhost:8080/api/apps/order-service/envs/FAT/clusters/default/namespaces/application

curl -X PUT  -H "Authorization: Bearer $TOKEN" -d '{"value":"200"}' $BASE/items/pool.size
curl -X POST -H "Authorization: Bearer $TOKEN" -d '{"title":"CI 게시"}' $BASE/publish
```

전체 API 목록은 [설계 문서 · API 목록](docs/DESIGN.md#9-接口一览)(중국어)을 참고하세요.

### Webhook

게시, 그레이 릴리스, 롤백 뒤에 Dbollo는 설정된 URL로 JSON을 POST합니다. 예약 게시가 실행되지 못하면(동결이나 윈도에 막혔거나 내용이 오래된 경우) `release.schedule-failed` / `release.schedule-stale`을 보냅니다.

> Webhook은 기본적으로 공인 주소로만 보낼 수 있습니다. 자기 호스트, 내부 네트워크, 클라우드 메타데이터 주소는 거부되며(생성할 때와 연결할 때마다 확인), 리다이렉트도 따르지 않습니다. 수신자가 내부에 있으면 서버 관리자가 `DBOLLO_WEBHOOK_ALLOW`로 그 대역을 허용합니다.

| 헤더 | 설명 |
| --- | --- |
| `X-Dbollo-Event` | 이벤트 이름. 본문의 `event`와 같음(예: `release.publish`) |
| `X-Dbollo-Delivery` | 이 알림의 고유 ID. 재시도해도 바뀌지 않으므로 수신 측에서 중복 제거에 사용 |
| `X-Dbollo-Signature` | 시크릿을 설정했을 때 `sha256=<hex>`. `HMAC-SHA256(secret, body)`로 계산 |

알림은 변경과 같은 데이터베이스 트랜잭션에서 `webhook_deliveries` 테이블에 기록되고, 커밋 후 어느 레플리카든 전송합니다. 변경을 처리한 레플리카가 전송 전에 죽어도, 60초 리스가 끝나면 다른 레플리카가 이어받으므로 사라지지 않습니다. 수신 측이 2xx가 아닌 응답을 주거나 타임아웃이 나면 1초, 5초, 30초, 2분, 10분, 30분 간격으로 재시도하며, 모두 7회(약 43분) 후 실패로 처리합니다. 전송은 **최소 한 번**이므로 `X-Dbollo-Delivery`로 중복을 제거하세요. 알림의 도착 순서는 보장되지 않으므로 본문의 `releaseId`를 기준으로 삼으세요.

"앱 설정 → Webhook" 아래의 전송 기록(앱 소유자가 볼 수 있음)에서 각 전송의 상태, 시도 횟수, 실패 이유, 다음 재시도 시각을 볼 수 있고, 상태, URL, 이벤트로 거를 수 있습니다. 행을 펼치면 보낸 내용 전체를 볼 수 있습니다. 실패했거나 취소된 전송은 수동으로 재시도할 수 있으며 같은 `X-Dbollo-Delivery`를 사용합니다. 완료된 기록은 7일간 보관합니다. API: `GET /api/apps/{app}/webhook-deliveries`, `POST /api/apps/{app}/webhook-deliveries/{id}/retry`.

### AI 어시스턴트 (MCP)

`dbollo mcp`는 읽기 전용 [MCP](https://modelcontextprotocol.io) 서버로, Claude Desktop, Claude Code, Cursor, VS Code 같은 AI 어시스턴트가 앱, 환경, 네임스페이스, 설정, 게시 기록, 변경 기록을 조회할 수 있게 합니다. 수정, 게시, 승인 도구는 전혀 없습니다. 본인의 Open API 토큰이나 사용자로 읽기 때문에 Dbollo의 권한 검사가 그대로 적용되고, 민감한 값은 항상 마스킹됩니다. stdio와 Streamable HTTP를 지원합니다:

```bash
claude mcp add dbollo -e DBOLLO_SERVER=http://localhost:8080 -e DBOLLO_TOKEN=dbk_xxx -- dbollo mcp
```

Claude Desktop, Cursor, VS Code 설정, 도구 목록, 마스킹 규칙은 [MCP 가이드](docs/MCP.en.md)(영어)를 참고하세요.

## 설정 항목

| 명령줄 인자 | 환경 변수 | 기본값 | 설명 |
| --- | --- | --- | --- |
| `-addr` | `DBOLLO_ADDR` | `:8080` | 수신 주소 |
| `-data` | `DBOLLO_DATA` | `./data` | `dbollo.db`와 `master.key`를 두는 데이터 디렉터리(SQLite 사용 시) |
| `-db` | `DBOLLO_DB` | 비어 있음(SQLite) | 데이터베이스 URL. 비어 있으면 데이터 디렉터리의 SQLite. `mysql://사용자:비밀번호@호스트:3306/DB명` 또는 `postgres://사용자:비밀번호@호스트:5432/DB명`이면 여러 레플리카 모드 |
| `-master-key-file` | `DBOLLO_MASTER_KEY_FILE` | | 마스터 키(16진수 64자)를 파일에서 읽음. Kubernetes Secret 마운트용 |
| `-kms` | `DBOLLO_KMS` | | 마스터 키를 Vault 또는 AWS KMS에 둠: `vault-transit://KEY`, `vault-kv://PATH`, `awskms://KEY-ID 또는 alias/NAME?region=R`. [키 관리](docs/KEYS.en.md) 참고 |
| `-previous-kms` | `DBOLLO_PREVIOUS_KMS` | | 이전 마스터 키. 이전 작업이나 복구 때 언랩에만 사용 |
| `-recovery-public-key` | `DBOLLO_RECOVERY_PUBLIC_KEY` | | 모든 데이터 키를 추가로 래핑하는 RSA 공개 키 파일. 오프라인 복구용(`dbollo keys gen-recovery-key`) |
| `-node-id` | `DBOLLO_NODE_ID` | 호스트 이름 + 무작위 접미사 | `/api/cluster`와 `/readyz`에 표시되는 레플리카 이름 |
| `-advertise` | `DBOLLO_ADVERTISE` | | 이 레플리카의 외부 주소(표시 전용) |
| `-client-auth-default` | `DBOLLO_CLIENT_AUTH_DEFAULT` | `enforce` | 모드를 지정하지 않고 만든 앱의 클라이언트 인증 모드: `enforce`(토큰 필수), `warn`(토큰 없이도 조회되지만 콘솔에 표시), `off`. [가이드](docs/CLIENT-AUTH.en.md) |
| `-client-auth-min` | `DBOLLO_CLIENT_AUTH_MIN` | `off` | 모든 앱에 적용되는 최소 모드. `warn`으로 모든 앱의 토큰 없는 클라이언트를 찾고, `enforce`로 전체 강제 |
| `-shutdown-delay` | `DBOLLO_SHUTDOWN_DELAY` | `0` | SIGTERM을 받으면 `/readyz`를 503으로 바꾸고 새 구독을 거절한 채 이 시간만큼 계속 처리한 뒤 구독을 닫고 종료. 로드 밸런서가 먼저 이 레플리카를 빼도록 하기 위함. Kubernetes 매니페스트에서는 `5s` |
| `-auth-config` | `DBOLLO_AUTH_CONFIG` | | 싱글 사인온(OIDC / OAuth2, CAS, LDAP) YAML 설정 파일. 비밀 값은 `${환경변수}`로 쓸 수 있음. [docs/SSO.en.md](docs/SSO.en.md)(영어) 참고 |
| `-trusted-origins` | `DBOLLO_TRUSTED_ORIGINS` | 없음 | 요청 자신의 `Host`와 싱글 사인온 `publicUrl` 말고도 브라우저 쓰기 요청을 허용할 출처(`https://dbollo.example.com` 등, 쉼표로 구분). 리버스 프록시가 `Host`를 바꾸고 브라우저가 `Sec-Fetch-Site`를 보내지 않을 때만 필요합니다 |
| `-trusted-proxies` | `DBOLLO_TRUSTED_PROXIES` | `127.0.0.0/8,::1/128` | 로드 밸런서 / 리버스 프록시의 주소 또는 CIDR(쉼표로 구분). 이 주소에서 온 요청만 `X-Forwarded-For` / `X-Real-IP`를 설정할 수 있고, 오른쪽부터 읽어 목록에 없는 첫 주소를 씁니다. `none`은 어떤 프록시도 믿지 않습니다. 로그인 제한은 이 주소로 세므로 프록시 뒤에서는 꼭 설정하세요 |
| `-webhook-allow` | `DBOLLO_WEBHOOK_ALLOW` | 비어 있음 | Webhook은 기본적으로 공인 주소로만 보낼 수 있습니다. 자기 호스트, 내부 네트워크, 링크 로컬(클라우드 메타데이터 `169.254.169.254` 포함)은 거부됩니다. 내부 수신자는 여기에 주소나 대역을 적습니다(예: `10.20.0.0/16`). `private`은 모든 내부 대역을 허용 |
| `-prometheus-url` | `DBOLLO_PROMETHEUS_URL` | 비어 있음 | 지표 게이트 기본 소스(`default`)인 Prometheus 주소. [docs/GATES.en.md](docs/GATES.en.md)(영어) 참고 |
| `-metric-sources` | `DBOLLO_METRIC_SOURCES` | 비어 있음 | 소스가 여럿이거나 인증이 필요할 때 쓰는 YAML 파일. 콘솔에서는 여기 정의한 소스만 고를 수 있고 주소는 입력할 수 없습니다 |
| `-db-wait` | `DBOLLO_DB_WAIT` | `0` | 시작할 때 데이터베이스에 연결되지 않으면 백오프로 재시도하며 최대 이 시간만큼 기다린 뒤 종료합니다. `0`은 계속 기다립니다. 그동안 `/livez`는 200, `/readyz`는 503 |
| `-demo` | | `false` | 빈 데이터베이스에 데모 데이터를 넣음 |
| `-version` | | | 버전 출력 |
| | `DBOLLO_ADMIN_PASSWORD` | 일회용(로그에 출력) | 첫 시작 때 만드는 admin의 비밀번호. 설정하지 않으면 일회용 비밀번호를 로그에 출력하고 첫 로그인 때 바꿔야 합니다(`-demo`는 `admin123`) |
| | `DBOLLO_LOGIN_MAX_FAILURES` | `5` | 계정을 잠그기 전까지 연속 실패 횟수. `0`이면 잠그지 않음 |
| | `DBOLLO_LOGIN_LOCK_MINUTES` | `15` | 잠금 시간(분) |
| | `DBOLLO_MASTER_KEY` | 자동 생성 | 민감한 설정의 마스터 키(16진수 64자). 설정하면 `master.key`를 읽지 않음. MySQL / PostgreSQL에서는 `-kms`가 없으면 필수(또는 `-master-key-file`). 모든 레플리카에서 같아야 하며, 데이터 키를 언랩하지 못하는 레플리카는 시작을 거부 |
| | `DBOLLO_KEY_REFRESH` | `10s` | 레플리카가 데이터 키를 다시 읽는 간격. 키 교체는 이 시간 안에 반영됨 |
| | `DBOLLO_EVENT_POLL` | `100ms` | 여러 레플리카 모드에서 다른 레플리카의 변경 이벤트를 읽는 간격. 레플리카 간 푸시 지연의 상한 |
| | `DBOLLO_WEBHOOK_POLL` | `1s` | 다른 레플리카가 남겼거나 재시도를 기다리는 Webhook을 확인하는 간격. 자기 레플리카의 알림은 커밋 직후 전송 |
| | `DBOLLO_TZ` | `Asia/Shanghai` | 새 릴리스 윈도의 기본 시간대(윈도마다 따로 설정 가능) |

> ⚠️ 운영 환경에서는 관리자 비밀번호를 안전하게 보관하고 `master.key`를 백업하세요(또는 `DBOLLO_MASTER_KEY`, `-kms`로 Vault / AWS KMS 사용). 마스터 키를 잃고 복구 키도 없으면 암호화된 민감한 설정을 복호화할 수 없습니다. 키 교체, Vault / KMS로 이전, 1.2에서 업그레이드, 복구는 [키 관리](docs/KEYS.en.md)를 참고하세요.

## 운영

- **프로브**: `GET /livez`는 프로세스가 응답하는지만 봅니다(Kubernetes liveness용). `GET /readyz`는 레플리카가 시작하는 중(데이터베이스 대기)이거나 종료하는 중일 때만 503입니다(readiness와 로드 밸런서용). 데이터베이스가 끊겨도 둘 다 200을 유지하고, 레플리카는 메모리의 설정으로 계속 응답하며, 본문의 `db`는 `down`, `dbollo_db_up`은 0이 됩니다. 이 메트릭에 알림을 거세요. `/healthz`는 기존 로드 밸런서 설정을 위해 `/readyz`와 같이 동작하며, 데이터베이스가 끊겨도 503이나 오류 내용을 반환하지 않습니다.
- **메트릭**: `GET /metrics`(Prometheus 형식). 요청 수, 설정 조회 수, 304 횟수, 게시 횟수, 푸시 이벤트 수, 현재 구독 연결 수, Webhook 성공 / 실패 / 대기 수. 여러 레플리카일 때는 `dbollo_leader`와 `dbollo_cluster_events_received_total`도 있습니다. Go 런타임 지표: `go_goroutines`, `go_memstats_heap_inuse_bytes`, `go_memstats_sys_bytes`, `go_gc_cycles_total`, `go_gc_pause_seconds_total`, `go_gc_pause_max_recent_seconds`.
- **클러스터 상태**: `GET /api/cluster`(관리자)로 레플리카 목록, 생존 여부, 현재 리더, 구독 연결 수를 봅니다.
- **백업**: SQLite는 서버를 멈추고 데이터 디렉터리를 복사하거나, 실행 중에 `sqlite3 dbollo.db ".backup backup.db"`를 실행합니다. MySQL / PostgreSQL은 각자의 도구로 백업하고, 마스터 키도 보관하세요. `dbollo export` / `dbollo import`로 앱 단위 내보내기와 가져오기도 할 수 있습니다. 절차와 복구 훈련은 [가이드](docs/BACKUP.en.md)를 보세요.
- **롤링 업그레이드**: 여러 레플리카 모드에서는 레플리카를 하나씩 재시작합니다. 마이그레이션은 시작할 때 데이터베이스 잠금을 잡고 실행되므로 동시에 시작해도 한 번만 실행됩니다.
- **정상 종료**: `SIGINT` / `SIGTERM`을 받으면 모든 푸시 연결을 닫고, 클라이언트는 자동으로 다시 연결합니다.
- **리버스 프록시**: SSE에는 버퍼링을 꺼야 합니다. Nginx라면 `/v1/watch`에 `proxy_buffering off;`와 충분히 긴 `proxy_read_timeout`을 설정하세요.
- **계정 복구**: `dbollo reset-password -user 이름 [-data 디렉터리 | -db URL] [-password-stdin]`으로 데이터베이스에 직접 비밀번호를 설정합니다.

### 1.3에서 업그레이드

1.4.0에서 보안 점검에서 나온 고위험 3건과 중위험 6건을 고쳤습니다. 다음 경우 설정을 바꿔야 할 수 있습니다:

1. **OIDC, OAuth2, CAS 로그인을 쓰면 `publicUrl`이 필수입니다.** 설정하지 않으면 서버가 시작되지 않습니다. 브라우저에서 여는 콘솔 주소를 모든 레플리카에 같은 값으로 넣으세요([싱글 사인온](docs/SSO.en.md)). LDAP만 쓰면 영향이 없습니다.
2. **클라이언트는 client 토큰만 쓸 수 있습니다.** Open API 토큰이나 알림 토큰으로 설정을 읽던 프로그램은 강제 모드에서 401을 받고, 다른 모드에서는 시크릿 값을 받지 못합니다. client 토큰으로 바꾸세요.
3. **API로 시크릿을 동기화하려면 원본 환경의 편집 권한이 필요합니다.** 콘솔의 동기화는 원래 시크릿을 고를 수 없어서 영향이 없습니다.
4. **싱글 사인온 방식을 여러 개 설정했다면, 계정은 그 계정을 만든 방식으로만 로그인할 수 있습니다.** 다른 방식의 같은 이름 사용자는 거부됩니다. 같은 사람들이 맞다면 그 방식에 `linkProviders`를 설정하세요([싱글 사인온](docs/SSO.en.md#same-names-in-several-providers)).
5. **그룹 규칙은 전체 이름으로 비교합니다.** ID 시스템이 그룹을 DN이나 경로로 보내는 경우(AD의 `memberOf`, Full group path를 켠 Keycloak), `adminGroups`·`allowedGroups`·`roles`에 짧은 이름만 쓴 규칙은 더 이상 맞지 않고, 관리자는 다음 로그인 때 관리자 권한을 잃습니다. 전체 DN이나 경로로 바꾸세요. 관리자만 그룹을 만들 수 있는 ID 시스템이라면 `shortGroupNames: true`로 예전 동작을 유지할 수 있습니다.
6. **OIDC에서 `email`을 사용자 이름으로 쓰면 ID 시스템이 이메일을 확인했어야 합니다**(`email_verified`가 `true`). 이 클레임을 보내지 않는 경우 `allowUnverifiedEmail: true`를 설정하세요.
7. **로그인 세션으로 API를 호출하는 스크립트는 `Content-Type: application/json`을 보내야 합니다.** 쿠키가 있는 쓰기 요청이 JSON이 아니면 415를 받습니다. Open API 토큰을 쓰는 스크립트는 영향이 없습니다. 다른 사이트(같은 도메인의 다른 서브도메인 포함)에서 오는 브라우저 쓰기 요청은 403입니다. 리버스 프록시가 `Host`를 바꾼다면 콘솔 주소를 `DBOLLO_TRUSTED_ORIGINS`에 추가하세요(`publicUrl`을 설정했다면 자동으로 신뢰합니다).

### 1.2에서 업그레이드

1.3에서는 다음 세 가지 때문에 업그레이드할 때 설정이 필요할 수 있습니다.

1. **Kubernetes 프로브.** readiness는 `/readyz`, liveness는 `/livez`를 쓰세요(`deploy/kubernetes`의 매니페스트는 이미 바뀌었습니다). `/healthz`는 남아 있고 `/readyz`와 같이 동작하므로 데이터베이스가 끊겨도 실패하지 않습니다. 데이터베이스 장애 감지에 썼다면 새 메트릭 `dbollo_db_up`으로 알림을 거세요.
2. **로드 밸런서나 리버스 프록시 뒤에서는 `DBOLLO_TRUSTED_PROXIES`를 설정하세요.** 기본으로는 이 호스트에서 온 `X-Forwarded-For`만 믿습니다. 설정하지 않으면 모든 사용자가 로그인 제한에서 프록시 주소를 함께 쓰게 되어, 30번 틀리면 그 프록시를 거친 로그인이 15분간 제한됩니다. 신뢰하지 않은 전달 헤더를 보낸 주소는 서버 로그에 남습니다.
3. **내부 주소로 가는 Webhook은 허용해야 합니다.** Webhook은 기본으로 공개 주소로만 보낼 수 있습니다. 내부나 로컬을 가리키는 기존 Webhook은 업그레이드 후 실패하고, 전송 기록에 차단됐다고 나옵니다. 받는 쪽 대역을 `DBOLLO_WEBHOOK_ALLOW`로 허용하세요.

### 1.1에서 업그레이드

1.2에는 계정 관리와 환경별 권한이 들어갔으며, 시작할 때 데이터베이스가 마이그레이션됩니다. 이미 쓰고 있는 팀은 세 가지를 확인하세요.

1. **편집자는 보호 환경을 더 이상 바꿀 수 없습니다.** PRO(그리고 보호 환경으로 지정한 곳)에서 앱 편집자는 조회만 합니다. 업그레이드 전후로 소유자가 필요한 사람에게 PRO 편집 권한을 주거나(앱 설정 → 멤버와 권한 → 조정), 관리자가 그 환경의 보호를 해제하세요. 소유자와 Open API 읽기·쓰기 토큰은 영향이 없습니다.
2. **`admin123`은 바꿔야 합니다.** `admin`이 아직 예전 기본 비밀번호라면 다음 로그인 때 새 비밀번호를 정하라고 하며, 그 전에는 다른 작업을 할 수 없습니다. 비밀번호 규칙도 `admin123` 같은 흔한 비밀번호를 거부합니다.
3. **롤링 업그레이드 중에는 버전이 섞입니다.** 아직 1.1인 레플리카는 환경별 권한을 모르므로, 모두 업그레이드한 뒤에 이 제한을 믿으세요.

한 환경으로 제한한 토큰은 이제 검색, 감사 로그, 승인 요청, 예약 릴리스, 동결에서도 그 환경만 봅니다.

## 성능

더 자세하고 재현 가능한 벤치마크는 **[벤치마크 보고서(영문)](docs/BENCHMARK.en.md)**([중국어판](docs/BENCHMARK.md))에 있습니다. 독립 프로세스, 최대 15,000개 SSE 연결, 기본 `net/http`와의 비교, CPU 프로파일을 포함하며 스크립트는 [`bench/`](bench/)에 있습니다. Dbollo를 CPU 2코어로 제한했을 때 한 번의 게시가 구독자 10,000명에게 도달하는 p99는 83–113 ms, 연결당 약 40 KB, 유휴 연결 10,000개에 0.01–0.02코어, GC 최장 정지는 3 ms 미만이었습니다.

아래 표는 이전의 프로세스 내 테스트(`make load`)입니다.

4코어 클라우드 VM 한 대에서 서버, 데이터베이스, 부하 생성기를 함께 돌려 측정했습니다(`make load`, `make load-cluster`). SSE 구독 연결 2,000개를 두고 한 번 게시해, 모든 구독자에게 푸시가 도착하기까지의 시간(게시 API 자체 시간 포함)을 쟀습니다. 조회는 동시성 32입니다.

| 구성 | 푸시 p50 | 푸시 p99 | 설정 조회 | 304 응답 |
| --- | --- | --- | --- | --- |
| SQLite 단일 노드 | 16.8 ms | 22.3 ms | 약 50,000회/초 | 약 61,000회/초 |
| PostgreSQL 17, 레플리카 1개 | 40.4 ms | 46.3 ms | 약 46,000회/초 | 약 59,000회/초 |
| PostgreSQL 17, 레플리카 3개 | 45.5 ms | 86.6 ms | 약 54,000회/초 | 약 64,000회/초 |
| MySQL 8.4, 레플리카 1개 | 31.6 ms | 37.2 ms | 약 50,000회/초 | 약 60,000회/초 |
| MySQL 8.4, 레플리카 3개 | 54.4 ms | 117.5 ms | 약 53,000회/초 | 약 60,000회/초 |

- 레플리카 3개에서는 구독자가 고르게 나뉩니다. 게시는 레플리카 하나에서 처리되고, 나머지 둘은 다음 이벤트 폴링(기본 100 ms마다)에서 변경을 받습니다. 레플리카 간에 구독자를 깨우는 데 실측으로 약 30 ms가 걸렸습니다.
- 레플리카 3개와 데이터베이스가 같은 4코어 머신, 같은 프로세스에서 돌았기 때문에 조회 처리량은 레플리카 수에 비례해 늘지 않았습니다. 실제 배치에서는 조회가 각 레플리카의 메모리 캐시에서 나가므로 처리량이 대체로 레플리카 수에 비례해 늘 것으로 예상합니다.
- 구독자 1명에게 푸시하는 지연은 약 1 ms입니다.
- 장애 조치(프로세스 3개 + 로드 밸런서 자동 테스트): Go SDK가 연결된 레플리카를 강제 종료하자, SDK는 약 1초 만에 다른 레플리카에 다시 연결해 다음 게시를 받았습니다. 리더를 강제 종료하자 10초 리스 안에 다른 레플리카가 이어받았습니다.

참고로 Apollo는 기본적으로 1초마다 데이터베이스를 스캔해 새 게시를 찾습니다. 위 수치는 규모를 가늠하기 위한 것이며, 실제 결과는 하드웨어와 네트워크에 따라 다릅니다. 더 큰 규모는 [벤치마크 보고서](docs/BENCHMARK.en.md)를 참고하세요.

## Dbollo vs Apollo

| 항목 | Dbollo | Apollo |
| --- | --- | --- |
| 배포 | 😄 바이너리 하나로 모든 환경을 관리. SQLite 내장으로 MySQL 없이 실행 | 😢 환경마다 Config / Admin Service, 그 외 Portal, Meta Server, Eureka. 환경 4개면 데이터베이스 최소 5개 |
| 푸시 | 😄 프로세스 내 이벤트 + SSE. 단일 구독자에게 약 1ms, 레플리카 간 약 30ms | 😢 기본적으로 매초 데이터베이스를 스캔하므로 최대 약 1초 지연, 모든 Config Service가 데이터베이스를 계속 폴링 |
| 그레이 릴리스 | 😄 비율(안정적인 버킷), IP / CIDR, 인스턴스 라벨 | 😢 IP, 라벨, AppId 정확히 일치만 가능. 비율 지정 불가 |
| 게시 전 검증 | 😄 문법 + JSON Schema(타입, 범위, 필수 키). 잘못된 설정은 게시할 수 없음 | 😢 형식이 파싱되는지만 확인. 타입이나 범위가 틀려도 게시됨 |
| 민감 설정 | 😄 AES-256-GCM 암호화 저장, 콘솔에서 마스킹, 모든 조회를 감사 기록 | 😢 평문으로 저장하고 평문으로 표시 |
| 롤백 | 😄 임의의 과거 버전으로. 초안도 함께 복원 가능 | 😢 UI에서는 직전 버전으로만 롤백 |
| 승인 | 😄 변경 요청, 자기 승인 금지, 초안이 바뀌면 요청 자동 만료, 전체 감사 기록 | 😢 릴리스 검토만 있고 요청이나 만료 확인은 없음 |
| 콘솔 | 😄 React 18 + TypeScript + shadcn/ui, 라이트 / 다크 테마 | 😢 AngularJS 1.x |

이 표에는 두 프로젝트 모두에 있고 Dbollo가 더 나은 기능만 실었습니다. Apollo는 수년간의 대규모 운영 실적과 더 큰 커뮤니티, 공식 .NET 클라이언트와 더 많은 커뮤니티 SDK를 갖추고 있습니다. 싱글 사인온과 환경 간 설정 동기화는 양쪽 모두 있습니다. 이런 부분에서는 Apollo가 더 성숙하거나 Dbollo와 비슷합니다. Apollo에 대한 자세한 분석은 [설계 문서](docs/DESIGN.md#1-apollo-分析)(중국어)에 있습니다.

## Apollo에서 마이그레이션

`dbollo import-apollo` 명령 하나로 Apollo의 앱, 환경, 클러스터, 네임스페이스(공개 네임스페이스와 연결 포함)와 **게시된** 설정을 Dbollo로 가져올 수 있습니다. 가져오기 전에 미리 볼 수 있고, 여러 번 실행해도 됩니다. 다시 실행하면 지난번 이후 Apollo에서 바뀐 부분만 반영됩니다.

### 설정 가져오기

Apollo를 읽는 방법은 세 가지이며, 하나를 고릅니다.

| 방법 | 옵션 | 알맞은 경우 |
| --- | --- | --- |
| ConfigDB 직접 읽기 | `--apollo-db 환경=DSN`(환경마다 하나) | Apollo 데이터베이스에 접속할 수 있다면 가장 좋습니다. 읽기 전용 계정이면 충분하고, 공개 네임스페이스가 어느 앱 소유인지도 정확히 압니다 |
| Open API | `--apollo-portal URL --apollo-token TOKEN` | 데이터베이스 권한을 받을 수 없을 때. 토큰은 Apollo의 "开放平台授权管理"에서 만들고 가져올 앱에 권한을 줍니다 |
| 스냅숏 파일 | `--snapshot FILE` | Apollo와 Dbollo가 서로 연결되지 않을 때. Apollo에 닿는 머신에서 `--export FILE`로 내보내고, 파일을 옮긴 뒤 가져옵니다 |

```bash
export DBOLLO_PASSWORD=...   # Dbollo 사용자 비밀번호. 기본 사용자는 admin(--user로 변경)

# 1. 미리 보기: 비교만 하고 쓰지 않음
dbollo import-apollo \
  --apollo-db DEV=mysql://reader:***@10.0.0.5:3306/ApolloConfigDB \
  --apollo-db PRO=mysql://reader:***@10.0.1.5:3306/ApolloConfigDB \
  --server http://dbollo.internal:8080 --dry-run

# 2. 문제가 없으면 --dry-run 없이 실행. 이후 언제든 다시 실행해 변경분을 반영할 수 있습니다
```

출력에는 만들 앱, 클러스터, 네임스페이스, 연결과 네임스페이스 인스턴스별 결과(게시 예정, 게시됨, 승인 대기, 변경 없음, 건너뜀, 실패)가 추가·변경·삭제된 key와 함께 나옵니다. 실패가 있으면 종료 코드는 1이고, `--report FILE`로 JSON 보고서도 저장할 수 있습니다.

대응 관계:

| Apollo | Dbollo |
| --- | --- |
| AppId | 앱 ID. 기본적으로 소문자로 바꿉니다(`SampleApp` → `sampleapp`). `--app-map SampleApp=sample-app`으로 이름을 바꿀 수 있습니다 |
| 환경 | 같은 이름의 환경. `--env-map PROD=PRO`로 대응시킵니다. Dbollo에 없는 환경은 오류가 나며, `--create-envs`를 붙이면 자동으로 만듭니다 |
| 클러스터 | 같은 이름의 클러스터. 없으면 자동으로 만듭니다 |
| 비공개 네임스페이스 | 같은 이름의 네임스페이스. 확장자는 그대로 둡니다(예: `datasource.json`). properties, json, yaml / yml은 형식을 유지하고, xml과 txt는 텍스트로 저장합니다 |
| 공개 네임스페이스와 연결 | 공개 네임스페이스와 연결 덮어쓰기. Apollo 연결 쪽의 게시가 Dbollo의 덮어쓰기 층이 됩니다 |
| 최신 유효 게시 | 초안에 쓴 뒤 새 버전으로 게시하고, 버전 설명에 Apollo의 게시 이름과 시간을 남깁니다 |
| 설정 항목 주석 | 설정 항목 주석 |

자주 쓰는 옵션: `--apps`, `--envs`로 일부만 가져옵니다. `--no-publish`는 초안만 쓰고 게시하지 않습니다. `--secret-keys default`는 비밀번호나 토큰 같은 key를 민감 설정으로 만듭니다. 민감 설정은 토큰이 있는 클라이언트만 읽을 수 있으니, 먼저 앱 토큰을 준비하세요. 모든 옵션은 `dbollo import-apollo -h`에서 볼 수 있습니다.

가져오기를 안전하게 하는 장치:

- Dbollo 관리 API로 쓰기 때문에 콘솔에서 작업할 때처럼 권한, 검증, 감사 로그, 푸시, Webhook이 모두 적용됩니다. 단일 노드든 여러 레플리카든 같습니다.
- 네임스페이스마다 초안을 통째로 바꾼 뒤 게시합니다. Dbollo의 현재 버전과 같으면 새 버전을 만들지 않으므로, 다시 실행해도 버전이 늘지 않습니다.
- Dbollo 쪽에 게시하지 않은 수정이 있는 네임스페이스는 건너뜁니다. 버려도 된다고 확인했다면 `--overwrite-drafts`를 붙입니다.
- 게시 승인이 필요한 네임스페이스는 게시 요청을 올립니다. 릴리스 윈도나 변경 동결에 막힌 것은 실패로 보고하며, 초안은 이미 쓰인 상태입니다.
- Apollo는 조회만 하고 바꾸지 않습니다. 스냅숏 파일에는 평문 설정이 들어 있어 권한 0600으로 저장합니다. 다 쓰면 지우세요.

### 가져오지 않는 것과 달라지는 점

- 그레이 브랜치와 게시하지 않은 수정: 최신 유효 게시만 가져오며, 두 경우 모두 보고서에 알려 줍니다.
- 사용자, 권한, Open API 토큰, 게시 이력.
- Dbollo가 저장할 수 없는 key(영문자, 숫자, `_ . - : [ ] / @`만 허용): 기본적으로 그 네임스페이스를 실패로 처리합니다. `--skip-invalid-keys`를 붙이면 그 key만 건너뜁니다.
- Apollo에서는 연결 쪽에서 게시한 JSON / YAML이 공개 층을 통째로 대체하지만, Dbollo는 두 층을 깊게 병합하므로 공개 층에만 있는 필드가 남습니다. 보고서에서 확인하라고 알려 줍니다.
- Apollo의 연결은 환경과 클러스터별로 적용되지만, Dbollo의 연결은 앱 단위라서 모든 환경이 공개 설정을 받습니다.
- Apollo 2.5 이전의 Open API로는 공개 네임스페이스가 어느 앱 소유인지 읽을 수 없습니다. 앱 하나에만 있으면 그 앱을 소유자로 보고 경고를 냅니다. 여러 앱에 있으면 `--public-owner TEST1.redis=InfraCommon`으로 지정하거나 `--apollo-db`를 쓰세요.

### 실제 Apollo로 검증

[`deploy/apollo-e2e/run.sh`](deploy/apollo-e2e/)는 Docker로 DEV, PRO 두 환경이 있는 Apollo 2.4.0을 띄우고 앱 4개, 형식 6가지, 덮어쓰기가 있는 공개 네임스페이스, 추가 클러스터, 그레이 브랜치, 게시하지 않은 수정을 준비합니다. 그런 다음 Open API와 ConfigDB 양쪽에서 새 Dbollo 두 대로 가져오고, 클라이언트가 양쪽에서 받는 설정을 비교합니다. 네임스페이스 인스턴스 35개 중 33개는 완전히 같고, 나머지 2개는 위에서 말한 예상된 차이(건너뛴 key, YAML 연결의 깊은 병합)입니다. 두 번째 가져오기에서는 아무것도 바뀌지 않습니다. 검증한 것은 Apollo 2.4.0뿐입니다. ConfigDB를 읽을 때 쓰는 테이블과 열은 Apollo 1.x에도 있지만 검증하지는 않았습니다.

### 클라이언트 전환

Apollo 클라이언트는 클라이언트 API가 달라서 Dbollo에 바로 연결할 수 없으므로 Dbollo SDK로 바꿉니다.

| Apollo | Dbollo |
| --- | --- |
| Portal / Open API 토큰 | 콘솔 / "Open API 읽기·쓰기와 게시" 토큰 |
| Java 클라이언트, `@Value` 핫 리로드 | Java SDK, Spring Boot Starter |
| `@ApolloConfigChangeListener` | `addChangeListener` / `DbolloConfigChangedEvent` |
| 그레이 규칙 | 그레이 릴리스(비율도 지정 가능) |
| 게시 검토 | 게시 승인 |

1. `import-apollo`로 설정을 가져와 콘솔에서 확인합니다.
2. 각 앱의 클라이언트 의존성을 Dbollo SDK로 바꾸고, 테스트 환경에서 그레이 릴리스로 확인한 뒤 환경별로 옮깁니다.
3. 전환하는 동안에는 Apollo를 기준으로 삼고, Apollo에서 바꾼 내용은 가져오기를 다시 실행해 반영합니다. 모든 앱을 옮긴 뒤에는 Apollo에서 더 이상 바꾸지 않습니다.

## 테스트

```bash
make test           # go vet + 레이스 감지기를 켠 전체 Go 테스트 + 콘솔 타입 검사와 단위 테스트
make test-postgres  # PostgreSQL에서 전체 Go 테스트. 클러스터와 장애 조치 포함(DB_POSTGRES로 접속 대상 지정)
make test-mysql     # MySQL에서 전체 Go 테스트(DB_MYSQL로 접속 대상 지정)
make test-java      # Java SDK 단위 테스트 + 실제 서버와의 통합 테스트(JDK 17+, Maven)
make test-python    # Python SDK 테스트(Python 3.10+, 먼저 pip install -e "sdk/python[test]")
make test-node      # Node.js SDK 테스트(Node.js 20+)
make load           # 로컬 부하 테스트
make load-cluster   # 레플리카 3개 부하 테스트. DBOLLO_TEST_DB 설정 필요
make bench          # 전체 벤치마크(docs/BENCHMARK.en.md). 독립 프로세스, PostgreSQL / MySQL은 Docker
```

`main`에 push할 때마다 GitHub Actions가 10개의 작업을 실행합니다. 서버와 콘솔, MySQL 8.4와 PostgreSQL 17 각각에서의 전체 Go 테스트(클러스터와 프로세스 3개 장애 조치 포함), 실제 Keycloak, CAS, OpenLDAP에 대한 싱글 사인온 테스트([`deploy/sso-dev`](deploy/sso-dev)), Java SDK(Java 17 + Spring Boot 3.5, Java 21 + Spring Boot 4.2), Python SDK(3.10, 3.13), Node.js SDK(20, 22)입니다. SDK 통합 테스트는 저장소 코드로 빌드한 실제 서버에 연결합니다.

| 영역 | 대상 |
| --- | --- |
| core | 게시와 조회, Schema 차단, 민감한 값의 암호화 / 마스킹 / 인증, 임의 버전 롤백, 비율 그레이 분포, 승인 흐름, 권한과 토큰, 클러스터 대체, 비교와 동기화, 검색, 공개 네임스페이스 병합과 푸시, 릴리스 윈도, 동결, 예약 게시, 그레이 중 전체 게시, 마이그레이션, Webhook 아웃박스와 장애 시 인계 |
| httpapi | 콘솔 전체 흐름, SSE와 롱 폴링 푸시, Webhook 서명과 전송 ID, 동결 시 409와 긴급 게시, 예약 게시 실행, 비밀번호 변경 |
| 클러스터 | 레플리카 간 푸시, 인스턴스 목록 공유, 유일한 리더와 인계, 예약 게시가 한 번만 실행됨, 동시 시작과 동시 게시, 다른 마스터 키 거부, 프로세스 3개 장애 조치 |
| sso | 설정 파싱과 `${VAR}`, 그룹-역할 연결, 클레임, CAS 응답 파싱. 가짜 인증 시스템에 대한 OIDC / OAuth2 / CAS 전체 로그인(위조된 콜백, state 재사용, 잘못된 nonce, 외부 리다이렉트). OpenLDAP 대상 LDAP. `deploy/sso-dev`에서 실제 Keycloak, CAS, OpenLDAP에 대한 E2E |
| 키 | 1.1 데이터베이스 가져오기, 온라인 키 교체와 백그라운드 재암호화(중단 후 재개, 실행자는 하나, 다른 레플리카의 새 키 로드), 폐기 거부 조건, 마스터 키 이전, 복구 키. CI에서 실제 Vault와 LocalStack으로 Vault Transit / KV와 AWS KMS 테스트 |
| formats | properties 왕복 변환, 형식별 검증, diff, JSON / YAML / text 병합 |
| SDK | Go, Java(27건), Python(28건), Node.js(30건): 그레이 푸시, 민감한 설정과 토큰, 롱 폴링, 인증, 서버 중단 중 캐시로 시작과 재연결, 푸시 지연 |
| web | 경로 이스케이프, 그레이 규칙과 릴리스 윈도 문구, 시간 형식, 오류 객체 |

## 디렉터리 구조

```
dbollo/
├── server/                    # Go 서버(모듈 github.com/Chenfyuan/dbollo/server)
│   ├── cmd/dbollo/            # 진입점
│   ├── internal/core/         # 도메인: 게시, 그레이, 승인, 공개 네임스페이스, 릴리스 관리, 권한, 감사, Webhook
│   ├── internal/formats/      # 형식별 파싱, JSON Schema 검증, diff, 병합
│   ├── internal/push/         # 프로세스 내 푸시 허브(레플리카 간은 core의 이벤트 테이블로 전달)
│   ├── internal/secure/       # 암호화, 세션, 토큰
│   ├── internal/httpapi/      # HTTP API와 메트릭
│   ├── internal/apolloimport/ # dbollo import-apollo: Apollo에서 가져오기
│   ├── internal/mcpserver/    # dbollo mcp: AI 어시스턴트용 읽기 전용 MCP 서버
│   ├── internal/webui/        # 내장되는 콘솔 빌드 결과물
│   └── sdk/dbollo/            # Go SDK
├── sdk/java/                  # Java SDK와 Spring Boot Starter(Maven)
├── sdk/python/                # Python SDK(동기 + asyncio)
├── sdk/node/                  # Node.js SDK(TypeScript, ESM + CommonJS)
├── web/                       # React + TypeScript 콘솔 (shadcn/ui + Tailwind)
├── deploy/                    # docker-compose와 Kubernetes 여러 레플리카 예제, Apollo 가져오기 실제 환경 테스트
├── docs/                      # 설계 문서와 스크린샷
├── scripts/dist.sh            # 여러 플랫폼용 아카이브 빌드
├── Dockerfile
└── Makefile
```

## 자주 묻는 질문

<details>
<summary><b>Apollo 클라이언트로 Dbollo에 연결할 수 있나요?</b></summary>

없습니다. Dbollo의 롱 폴링은 Apollo의 방식을 따르지만 경로와 파라미터가 다릅니다. Dbollo SDK를 쓰거나 HTTP API를 직접 호출하세요. 설정은 `dbollo import-apollo`로 한 번에 가져올 수 있습니다. [Apollo에서 마이그레이션](#apollo에서-마이그레이션)을 참고하세요.
</details>

<details>
<summary><b>SQLite 단일 노드를 운영에 써도 되나요?</b></summary>

설정 서버가 잠깐 멈춰도 괜찮은 환경이라면 됩니다. SQLite 모드에는 고가용성이 없어서 서버가 멈춘 동안 게시할 수 없지만, 실행 중인 앱에는 영향이 없고 새로 시작하는 앱은 SDK의 로컬 캐시로 시작합니다. 고가용성이 필요하면 `DBOLLO_DB`에 MySQL이나 PostgreSQL을 지정하고 여러 레플리카로 실행하세요.
</details>

<details>
<summary><b>Dbollo가 내려가면 업무 앱은 어떻게 되나요?</b></summary>

실행 중인 앱은 메모리의 설정을 계속 쓰고, 새로 시작하는 앱은 로컬 캐시(`CacheDir` / `cache_dir`)에서 지난 설정을 읽습니다. SDK는 자동으로 다시 연결하고, 복구 뒤 중단 중의 변경을 받아옵니다. Spring Boot Starter는 서버와 캐시 어디에서도 설정을 얻지 못하면 기본적으로 시작을 멈춥니다. `fail-fast: false`로 끌 수 있습니다.
</details>

<details>
<summary><b>마스터 키를 잃어버리면 어떻게 되나요?</b></summary>

오프라인 복구 키(`-recovery-public-key`)가 있으면 복구용 개인 키와 `dbollo keys rewrap`으로 새 마스터 키에 모두 복구할 수 있습니다([키 관리](docs/KEYS.en.md#backup-and-recovery)). 없으면 암호화된 민감한 설정을 복호화할 수 없게 되어 다시 입력해야 합니다. 마스터 키는 데이터베이스 백업과 다른 곳에 안전하게 보관하거나 Vault / AWS KMS에 두세요.
</details>

<details>
<summary><b>왜 WebSocket이나 gRPC가 아니라 SSE인가요?</b></summary>

SSE는 일반 HTTP 응답이라 대부분의 프록시와 게이트웨이를 통과하고, curl로 디버깅할 수 있으며, 재연결 방식도 갖추고 있습니다. 주의할 점은 리버스 프록시의 버퍼링을 꺼야 한다는 것뿐입니다. SSE가 통하지 않는 환경에서는 Java, Python, Node.js SDK가 롱 폴링으로 자동 전환합니다. Go SDK는 SSE만 쓰고, 끊기면 자동으로 다시 연결합니다.
</details>

<details>
<summary><b>인스턴스 하나로 클라이언트를 얼마나 감당할 수 있나요?</b></summary>

Dbollo를 CPU 2코어로 제한했을 때 동시 구독 10,000개 연결의 푸시 p99는 83–113 ms, 메모리는 약 0.4 GB였고, SQLite에서 15,000개 연결의 p99는 131 ms였습니다([벤치마크 보고서](docs/BENCHMARK.en.md)). 조회는 메모리 캐시에서 나가며(인코딩된 응답을 릴리스별로 캐시) CPU 1코어당 초당 약 50,000~60,000회입니다. 연결이 더 많다면 여러 레플리카로 나눌 수 있습니다.
</details>

<details>
<summary><b>여러 레플리카에서 쓰기가 충돌하지 않나요?</b></summary>

충돌하지 않습니다. 쓰기 트랜잭션은 데이터베이스 안에서 직렬로 실행되므로 버전 번호가 겹치지 않습니다. 게시는 자주 일어나지 않는 작업이며, 테스트에서 레플리카 4개가 동시에 40번 편집하고 게시해도 결과는 완전하고 일관되었습니다.
</details>

<details>
<summary><b>싱글 사인온을 지원하나요?</b></summary>

지원합니다. OIDC / OAuth 2.0(Keycloak, Okta, Azure AD 등), CAS, LDAP / Active Directory를 여러 개 함께 설정할 수 있습니다. 첫 로그인 때 계정을 자동으로 만들고, 그룹을 관리자와 앱 역할에 연결합니다. Dbollo 자체 비밀번호 로그인은 관리자로 제한할 수 있습니다. 회사 고유의 주소와 비밀 값은 직접 작성하는 YAML 파일에 넣습니다. [싱글 사인온 가이드](docs/SSO.en.md)(영어)를 참고하세요.
</details>

## 현황과 로드맵

Dbollo는 새 프로젝트입니다. 1.0.0은 2026-12-18에 출시했고, 이후 변경은 [CHANGELOG](CHANGELOG.md)(중국어)의 "미출시" 항목에 있습니다. 현재 상황은 다음과 같습니다.

- 서버, 콘솔, SDK 4종 모두 자동 테스트가 있고, CI는 SQLite, MySQL, PostgreSQL 모두에서 통과합니다.
- 레플리카 3개 docker-compose 예제는 처음부터 끝까지 동작을 확인했습니다(PostgreSQL + 레플리카 3개 + Nginx에서, 한 레플리카의 게시가 다른 레플리카의 SSE 구독자에게 도착).
- 저장소의 Dockerfile과 3개 레플리카 Kubernetes 매니페스트는 단일 노드 k3s에서 실측했습니다([배포 실측 보고서](docs/DEPLOY-TEST.en.md)). 여러 노드, Ingress, 클라우드 로드 밸런서는 아직 실제 클러스터에서 검증하지 않았습니다.
- 1.0 이후 추가한 콘솔 화면(공개 네임스페이스, 릴리스 관리, 계정 설정, Webhook 전송 기록)은 타입 검사, 단위 테스트, 빌드, API 스모크 테스트는 통과했지만, 브라우저에서 한 화면씩 눈으로 확인하지는 않았습니다.
- 1.2.0부터 Docker 이미지는 태그로 실행되는 Publish 워크플로가 ghcr.io에 공개합니다. 같은 워크플로가 Java, Python, Node.js SDK도 Maven Central, PyPI, npm에 공개하지만, 공개용 계정 설정이 끝나기 전까지는 각 SDK README에 따라 소스에서 설치하세요.

알려진 제약:

- SQLite 모드에는 고가용성이 없고, 서버의 짧은 중단은 클라이언트 캐시로 버팁니다.
- 여러 레플리카 모드에서 쓰기는 직렬로 실행됩니다. 데이터베이스 자체의 고가용성은 MySQL / PostgreSQL의 복제나 관리형 서비스에 의존합니다.
- 여러 레플리카 모드에서 다른 레플리카의 변경은 최대 이벤트 폴링 한 번(기본 100 ms)만큼 늦게 푸시됩니다. 레플리카가 강제 종료되면 거기에 연결된 클라이언트는 SDK의 재연결(첫 시도 약 1초)을 기다려야 합니다. 연결이 끊기지 않은 채 레플리카가 멈추면 SDK는 스트림이 70초 동안 조용해진 뒤 다른 레플리카로 옮겨 갑니다.
- Webhook 전송은 최소 한 번이라 드물게 중복될 수 있고, 알림의 도착 순서도 보장되지 않습니다.
- 공개 네임스페이스를 게시하면 Webhook은 소유 앱에서만 발생하고 연결한 앱에서는 발생하지 않습니다(클라이언트 푸시에는 영향 없음).
- JSON 병합 결과는 키 순서로 정렬됩니다. 덮어쓴 YAML 노드의 주석은 보존되지 않습니다.
- 예약 게시는 1초마다 확인하므로 실행 시각의 정밀도는 약 1초입니다. 서버가 멈춘 동안 예정 시각이 지난 게시는 시작 후에 실행됩니다(윈도와 동결 확인은 그대로 적용).
- 비밀번호를 바꾸면 그 사용자의 다른 로그인은 모든 레플리카에서 즉시 무효가 됩니다. 액세스 토큰에는 영향이 없으므로 필요하면 따로 폐기하세요.

로드맵:

- [x] MySQL / PostgreSQL 저장소와 여러 레플리카 구성
- [x] 공개 네임스페이스와 연결 덮어쓰기
- [x] Java SDK와 Spring Boot 통합
- [x] Python, Node.js SDK
- [x] 예약 게시, 릴리스 윈도, 변경 동결
- [x] 신뢰할 수 있는 Webhook 전송과 전송 기록
- [x] 콘솔에서 비밀번호 변경
- [x] Apollo 설정 가져오기(`dbollo import-apollo`)
- [x] 싱글 사인온: OIDC / OAuth2, CAS, LDAP([가이드](docs/SSO.en.md))
- [x] AI 어시스턴트용 읽기 전용 MCP 서버(`dbollo mcp`)
- [x] 계정 관리(비활성화, 삭제, 초기화, 잠금)와 환경별 권한
- [x] Docker 이미지 공개(ghcr.io)
- [x] 앱·환경 단위 설정 내보내기와 가져오기(`dbollo export` / `dbollo import`, [가이드](docs/BACKUP.en.md))
- [ ] SDK를 Maven Central, PyPI, npm에 공개(워크플로 준비 완료, 계정 설정 대기)

1.4 지표 게이트와 2.0 AI 설정(세부 내용, 순서, 작업량은 [로드맵](docs/ROADMAP.en.md), 영어):

- [x] 1.4 지표 게이트: 그레이 릴리스 중 Prometheus 지표나 알림으로 자동 일시 중지·취소([설명](docs/GATES.en.md), 영어)
- [x] 1.4 단계적 자동 롤아웃: 단계마다 게이트를 통과하면 확대
- [ ] 2.0 AI용 네임스페이스 형식 `prompt`, `model-route`, 선택적 버전 라벨
- [ ] 2.0 SDK 결과 보고, 품질 점수·비용·지연·오류율 기준 그레이 릴리스
- [ ] 2.0 게시 전 평가 게이트, 결과를 승인 요청에 기록
- [ ] 2.0 모델 API 키 만료 알림, 앱·환경별 호출 한도와 비용 상한
- [ ] 2.0 값의 출처를 설명하는 MCP 도구, 초안과 요청만 할 수 있는 `mcp:draft` 토큰
- [ ] 2.0 키별 변경 이력, 설정 버전을 OpenTelemetry / Langfuse 트레이스에 기록

## 기여하기

Issue와 Pull Request를 환영합니다. 개발 환경, 코드 규칙, 절차는 [CONTRIBUTING.md](CONTRIBUTING.md)(영어)를 참고하세요. 제출하기 전에 `make test`를 실행하고, Go 코드는 `gofmt`로 정리해 주세요.

## 보안

보안 문제는 공개 Issue에 쓰지 말고 [SECURITY.md](SECURITY.md)의 방법으로 비공개로 알려 주세요.

## 라이선스와 감사의 말

Dbollo는 [Apache License 2.0](LICENSE)으로 공개합니다.

Dbollo의 모델과 많은 설계는 [Apollo](https://github.com/apolloconfig/apollo)에서 영감을 받았습니다. Apollo 팀과 커뮤니티의 오랜 노력에 감사드립니다.

## Star History

<a href="https://www.star-history.com/#Chenfyuan/dbollo&Date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=Chenfyuan/dbollo&type=Date&theme=dark" />
    <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=Chenfyuan/dbollo&type=Date" />
    <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=Chenfyuan/dbollo&type=Date" />
  </picture>
</a>
