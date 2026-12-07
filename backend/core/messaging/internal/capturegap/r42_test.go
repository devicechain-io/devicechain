// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capturegap

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// r42Read is one sampler read from GKE round 42 (25k/s, rc.2 images), copied
// from the sampler's own KV checkpoint, polled about three times a second for
// the whole arm. Times are 2026-12-07 UTC.
type r42Read struct {
	started, at, leader    string
	capture, before, after uint64
	mqttLastAt             string
}

// r42Advisory is a capture leader advisory, at the time the sampler received
// it, as the checkpoint's RecoveryAfter records it.
type r42Advisory struct {
	id, leader, at string
}

func r42Time(clock string) time.Time {
	at, err := time.Parse(time.RFC3339Nano, "2026-12-07T"+clock+"Z")
	if err != nil {
		panic(err)
	}
	return at
}

func (r r42Read) snapshot() Snapshot {
	return Snapshot{
		Started: r42Time(r.started), At: r42Time(r.at),
		CaptureGeneration: r42Time("07:02:33.187221845"), MQTTGeneration: r42Time("07:04:12.315099281"),
		CaptureLeader: r.leader, MQTTLeader: "dc-nats-2",
		CaptureSeq: r.capture, MQTTBefore: r.before, MQTTAfter: r.after,
		MQTTLastAt: r42Time(r.mqttLastAt),
	}
}

// r42Natural is the natural capture leader move of round 42: dc-nats-2 to
// dc-nats-1 at T0+68, while the broker was overloaded (9.6 cores, PUBACK p99
// 2-5 s). The capture apply lag was swinging by tens of thousands between
// reads, and it was about 217,000 behind at the read the incident took as its
// checkpoint (07:32:36.35). After the move the new leader's reads put the
// deficit 123,000 to 164,000 BELOW that checkpoint: capture appeared to have
// stored far more than the MQTT store accepted, which it cannot have. The
// incident settled on them at an estimate of 0, absorbed the follow-on
// election at 07:32:58 and ended covered with an upper bound of 165,926, while
// the oracle found about 259,000 acknowledged events missing across the two.
var r42Natural = []r42Read{
	{"07:31:53.205754264", "07:31:53.234043053", "dc-nats-2", 1796627311924, 420728, 420728, "07:31:52.827397021"},
	{"07:31:54.391493883", "07:31:54.402159063", "dc-nats-2", 1796627327619, 447011, 447011, "07:31:53.826339169"},
	{"07:31:55.468143028", "07:31:55.477378838", "dc-nats-2", 1796627342194, 472542, 472542, "07:31:55.026358561"},
	{"07:31:56.507340186", "07:31:56.512155265", "dc-nats-2", 1796627361072, 501650, 501650, "07:31:56.12913431"},
	{"07:31:57.561872132", "07:31:57.566483741", "dc-nats-2", 1796627382608, 534271, 534271, "07:31:57.326380612"},
	{"07:31:58.636880937", "07:31:58.645388946", "dc-nats-2", 1796627408725, 537677, 538059, "07:31:58.626364276"},
	{"07:31:59.657264355", "07:31:59.917785351", "dc-nats-2", 1796627432322, 569498, 569498, "07:31:58.826355479"},
	{"07:32:01.057917263", "07:32:01.066512442", "dc-nats-2", 1796627452641, 609317, 609317, "07:32:00.327416586"},
	{"07:32:02.109586779", "07:32:02.129504048", "dc-nats-2", 1796627478437, 634300, 634924, "07:32:02.126340599"},
	{"07:32:03.172847495", "07:32:03.212915793", "dc-nats-2", 1796627506070, 643209, 643498, "07:32:03.126356847"},
	{"07:32:04.295943127", "07:32:04.306788557", "dc-nats-2", 1796627531246, 677927, 677927, "07:32:03.32637167"},
	{"07:32:05.512823266", "07:32:05.534945874", "dc-nats-2", 1796627553082, 723214, 723214, "07:32:04.926477369"},
	{"07:32:06.625140769", "07:32:06.636195608", "dc-nats-2", 1796627571233, 749696, 750249, "07:32:06.62682761"},
	{"07:32:07.660712806", "07:32:07.688741264", "dc-nats-2", 1796627591035, 759539, 759539, "07:32:06.62682761"},
	{"07:32:08.879013463", "07:32:08.883011983", "dc-nats-2", 1796627614052, 809817, 809817, "07:32:08.426340763"},
	{"07:32:09.887292812", "07:32:09.902802011", "dc-nats-2", 1796627633858, 832241, 834428, "07:32:09.826447768"},
	{"07:32:11.020181894", "07:32:11.023328434", "dc-nats-2", 1796627653965, 837863, 837863, "07:32:09.826447768"},
	{"07:32:12.168325435", "07:32:12.174324355", "dc-nats-2", 1796627673025, 884616, 884616, "07:32:11.426423777"},
	{"07:32:13.341923606", "07:32:13.378754574", "dc-nats-2", 1796627696784, 924456, 924456, "07:32:13.226343249"},
	{"07:32:14.451012119", "07:32:14.458739278", "dc-nats-2", 1796627723859, 950437, 950437, "07:32:14.127121064"},
	{"07:32:15.79124043", "07:32:15.80409241", "dc-nats-2", 1796627760732, 978980, 978980, "07:32:15.12638816"},
	{"07:32:16.838310057", "07:32:16.863295716", "dc-nats-2", 1796627776482, 1012780, 1012780, "07:32:16.526346242"},
	{"07:32:17.927466241", "07:32:17.943245631", "dc-nats-2", 1796627805169, 1012780, 1012780, "07:32:16.526346242"},
	{"07:32:19.215916176", "07:32:19.222068765", "dc-nats-2", 1796627831685, 1050610, 1050610, "07:32:18.326346152"},
	{"07:32:20.249054273", "07:32:20.252771853", "dc-nats-2", 1796627848408, 1089548, 1089548, "07:32:19.726727134"},
	{"07:32:21.271919621", "07:32:21.28804825", "dc-nats-2", 1796627869525, 1095263, 1099215, "07:32:21.226342529"},
	{"07:32:22.301464928", "07:32:22.353672535", "dc-nats-2", 1796627884753, 1137480, 1137480, "07:32:21.426365232"},
	{"07:32:23.359922014", "07:32:23.398125412", "dc-nats-2", 1796627898376, 1175227, 1175227, "07:32:23.326486883"},
	{"07:32:24.578324712", "07:32:24.585430231", "dc-nats-2", 1796627924290, 1181504, 1181504, "07:32:23.326486883"},
	{"07:32:25.732484193", "07:32:25.770279261", "dc-nats-2", 1796627955976, 1217747, 1217747, "07:32:24.926376078"},
	{"07:32:26.869137945", "07:32:27.177761809", "dc-nats-2", 1796627983546, 1258241, 1258241, "07:32:26.326344791"},
	{"07:32:28.407016386", "07:32:28.413023396", "dc-nats-2", 1796628021542, 1288103, 1288103, "07:32:27.726356494"},
	{"07:32:29.461635612", "07:32:29.492197321", "dc-nats-2", 1796628045963, 1325195, 1325195, "07:32:29.226612088"},
	{"07:32:30.590311015", "07:32:30.607453504", "dc-nats-2", 1796628068797, 1325195, 1325195, "07:32:29.226612088"},
	{"07:32:31.86033622", "07:32:31.918491007", "dc-nats-2", 1796628091855, 1367151, 1367151, "07:32:31.026472087"},
	{"07:32:33.02589865", "07:32:33.03198287", "dc-nats-2", 1796628110553, 1376121, 1376227, "07:32:33.026347119"},
	{"07:32:34.061348307", "07:32:34.114421105", "dc-nats-2", 1796628130228, 1432206, 1432206, "07:32:33.326351614"},
	{"07:32:35.259401156", "07:32:35.265022806", "dc-nats-2", 1796628151191, 1432206, 1432206, "07:32:33.326351614"},
	{"07:32:36.346101841", "07:32:36.35078866", "dc-nats-2", 1796628170729, 1497191, 1497191, "07:32:36.327471802"},
	{"07:32:37.412699286", "07:32:37.432195765", "dc-nats-2", 1796628192124, 1497191, 1497191, "07:32:36.327471802"},
	{"07:32:38.870563472", "07:32:38.90234854", "", 1796628192124, 1497191, 1497191, "07:32:36.327471802"},
	{"07:32:39.466431401", "07:32:39.560386896", "", 1796628192124, 1541490, 1550422, "07:32:39.527194694"},
	{"07:32:39.814256474", "07:32:39.829769963", "", 1796628192124, 1579044, 1579044, "07:32:39.628932275"},
	{"07:32:40.840940761", "07:32:40.888011749", "", 1796628192124, 1579044, 1579044, "07:32:39.628932275"},
	{"07:32:41.994547952", "07:32:42.001095932", "", 1796628192124, 1616649, 1617641, "07:32:41.926346753"},
	{"07:32:43.0060914", "07:32:43.127154714", "", 1796628192124, 1644209, 1644209, "07:32:42.151817242"},
	{"07:32:44.670697646", "07:32:44.732027012", "dc-nats-1", 1796628523429, 1685505, 1685505, "07:32:43.62635052"},
	{"07:32:45.218667827", "07:32:45.235705487", "dc-nats-1", 1796628523429, 1726929, 1726929, "07:32:45.126339515"},
	{"07:32:45.508905663", "07:32:45.56129484", "dc-nats-1", 1796628523429, 1726929, 1726929, "07:32:45.126339515"},
	{"07:32:46.010129577", "07:32:46.021166977", "dc-nats-1", 1796628523429, 1726929, 1726929, "07:32:45.126339515"},
	{"07:32:47.025317645", "07:32:47.187119497", "dc-nats-1", 1796628523429, 1766950, 1775214, "07:32:47.026508426"},
	{"07:32:48.320696969", "07:32:48.331506259", "dc-nats-1", 1796628525136, 1775214, 1775214, "07:32:47.026508426"},
	{"07:32:49.359891826", "07:32:49.409025493", "dc-nats-1", 1796628532463, 1813167, 1821550, "07:32:49.326400683"},
	{"07:32:50.422772522", "07:32:50.474043219", "dc-nats-1", 1796628537229, 1837572, 1837572, "07:32:49.426357874"},
	{"07:32:51.542483984", "07:32:51.554502524", "dc-nats-1", 1796628547738, 1878134, 1879815, "07:32:51.526553068"},
	{"07:32:52.570908882", "07:32:52.575390342", "dc-nats-1", 1796628557000, 1881926, 1881926, "07:32:51.526553068"},
	{"07:32:53.660518926", "07:32:53.698113914", "dc-nats-1", 1796628566871, 1938962, 1938962, "07:32:53.526364231"},
	{"07:32:54.77151969", "07:32:54.785989649", "dc-nats-1", 1796628590150, 1938962, 1938962, "07:32:53.526364231"},
	{"07:32:55.844334315", "07:32:55.907244822", "dc-nats-1", 1796628607999, 1991847, 1995336, "07:32:55.827258088"},
	{"07:32:57.053066453", "07:32:57.077326872", "dc-nats-1", 1796628619679, 1995967, 1995967, "07:32:55.827258088"},
	{"07:32:58.173027316", "07:32:58.237598333", "", 1796628619679, 1995967, 1995967, "07:32:55.827258088"},
	{"07:32:58.532722898", "07:32:58.602344234", "", 1796628619679, 2029962, 2032523, "07:32:58.526572541"},
	{"07:32:58.883330709", "07:32:59.050882851", "", 1796628619679, 2057011, 2057011, "07:32:58.627860422"},
	{"07:32:59.47157803", "07:32:59.559628595", "", 1796628619679, 2057011, 2057011, "07:32:58.627860422"},
	{"07:33:00.672932748", "07:33:00.702146297", "", 1796628619679, 2057011, 2057011, "07:32:58.627860422"},
	{"07:33:01.891181316", "07:33:01.898354486", "dc-nats-1", 1796628839155, 2128526, 2128526, "07:33:01.626346991"},
	{"07:33:02.154513062", "07:33:02.264733817", "dc-nats-1", 1796628839155, 2128526, 2128526, "07:33:01.626346991"},
	{"07:33:02.689286755", "07:33:02.728442193", "dc-nats-1", 1796628839155, 2128526, 2128526, "07:33:01.626346991"},
	{"07:33:03.109068104", "07:33:03.134279563", "dc-nats-1", 1796628839155, 2128526, 2128526, "07:33:01.626346991"},
	{"07:33:04.15635338", "07:33:04.16514796", "dc-nats-1", 1796628839155, 2197324, 2197324, "07:33:03.826453987"},
	{"07:33:05.183491118", "07:33:05.216306566", "dc-nats-1", 1796628840768, 2197324, 2197324, "07:33:03.826453987"},
	{"07:33:06.265502052", "07:33:06.295186961", "dc-nats-1", 1796628853512, 2197324, 2197324, "07:33:03.826453987"},
	{"07:33:07.368631566", "07:33:07.616856614", "dc-nats-1", 1796628870724, 2269765, 2269765, "07:33:07.226710702"},
	{"07:33:08.887363089", "07:33:08.986048334", "dc-nats-1", 1796628883640, 2269765, 2269765, "07:33:07.226710702"},
	{"07:33:10.011308511", "07:33:10.054675919", "dc-nats-1", 1796628893055, 2295639, 2302808, "07:33:10.026605297"},
	{"07:33:11.061023938", "07:33:11.064900267", "dc-nats-1", 1796628915629, 2346120, 2346120, "07:33:10.329289762"},
	{"07:33:12.148258732", "07:33:12.18687951", "dc-nats-1", 1796628946073, 2346120, 2346120, "07:33:10.329289762"},
	{"07:33:13.240157946", "07:33:13.247158226", "dc-nats-1", 1796628964127, 2346120, 2346120, "07:33:10.329289762"},
	{"07:33:14.259221554", "07:33:14.321936121", "dc-nats-1", 1796628983490, 2401340, 2408387, "07:33:14.228952465"},
	{"07:33:15.369278248", "07:33:15.378351837", "dc-nats-1", 1796628995198, 2442139, 2442139, "07:33:14.426347158"},
	{"07:33:16.423031444", "07:33:16.599645635", "dc-nats-1", 1796629023908, 2442139, 2442139, "07:33:14.426347158"},
	{"07:33:17.85931354", "07:33:17.86788882", "dc-nats-1", 1796629067634, 2442139, 2442139, "07:33:14.426347158"},
	{"07:33:18.908077027", "07:33:19.089658368", "dc-nats-1", 1796629106391, 2542139, 2542139, "07:33:18.629050365"},
	{"07:33:20.135783144", "07:33:20.147924123", "dc-nats-1", 1796629120818, 2542139, 2542139, "07:33:18.629050365"},
	{"07:33:21.167455982", "07:33:21.176593381", "dc-nats-1", 1796629163263, 2542139, 2542139, "07:33:18.629050365"},
	{"07:33:22.217918518", "07:33:22.250265806", "dc-nats-1", 1796629190411, 2542139, 2542139, "07:33:18.629050365"},
	{"07:33:23.74209519", "07:33:23.763259819", "dc-nats-1", 1796629238706, 2542139, 2542139, "07:33:18.629050365"},
	{"07:33:25.31657671", "07:33:25.405691905", "dc-nats-1", 1796629274530, 2572949, 2577753, "07:33:25.327859804"},
	{"07:33:27.292912499", "07:33:27.394966784", "dc-nats-1", 1796629360191, 2642139, 2642139, "07:33:25.526358737"},
	{"07:33:29.332205934", "07:33:29.477744377", "dc-nats-1", 1796629472360, 2658474, 2683814, "07:33:29.4269605"},
	{"07:33:30.674963046", "07:33:30.703199595", "dc-nats-1", 1796629477365, 2709520, 2709520, "07:33:29.526342382"},
	{"07:33:31.930680162", "07:33:31.95439186", "dc-nats-1", 1796629489369, 2721035, 2721035, "07:33:31.526603574"},
	{"07:33:33.257793664", "07:33:33.377226668", "dc-nats-1", 1796629502383, 2736242, 2737770, "07:33:33.327208774"},
	{"07:33:34.825203334", "07:33:34.856108452", "dc-nats-1", 1796629517274, 2752915, 2753654, "07:33:34.826341418"},
	{"07:33:36.013362383", "07:33:36.113632188", "dc-nats-1", 1796629536331, 2767189, 2767189, "07:33:35.926432805"},
	{"07:33:37.572887733", "07:33:37.592940032", "dc-nats-1", 1796629558544, 2795029, 2795029, "07:33:37.4263387"},
	{"07:33:38.605259651", "07:33:38.62488907", "dc-nats-1", 1796629575954, 2805450, 2805450, "07:33:38.126388501"},
	{"07:33:40.092468385", "07:33:40.101646555", "dc-nats-1", 1796629603265, 2837514, 2838670, "07:33:40.026593352"},
	{"07:33:41.206243478", "07:33:41.326029972", "dc-nats-1", 1796629625443, 2858333, 2858333, "07:33:41.130384669"},
	{"07:33:42.553095519", "07:33:42.606988236", "dc-nats-1", 1796629653705, 2882229, 2888863, "07:33:42.526367562"},
	{"07:33:43.881680071", "07:33:43.930881559", "dc-nats-1", 1796629682155, 2901461, 2901461, "07:33:43.226644423"},
	{"07:33:45.652431111", "07:33:45.895157379", "dc-nats-1", 1796629723575, 2949579, 2949579, "07:33:45.526367731"},
	{"07:33:47.011598282", "07:33:47.033363581", "dc-nats-1", 1796629754023, 2978536, 2978536, "07:33:46.927184723"},
	{"07:33:48.40483222", "07:33:48.41186349", "dc-nats-1", 1796629790599, 3024563, 3024563, "07:33:48.226387974"},
	{"07:33:49.445556657", "07:33:49.450112587", "dc-nats-1", 1796629809574, 3024563, 3024563, "07:33:48.226387974"},
	{"07:33:50.456727395", "07:33:50.486841404", "dc-nats-1", 1796629841689, 3024563, 3024563, "07:33:48.226387974"},
}

var r42Advisories = []r42Advisory{
	{"q6b7IshAVfYLRYYpDE5kqt", "dc-nats-1", "07:32:44.666956356"},
	{"q6b7IshAVfYLRYYpDE65rX", "dc-nats-1", "07:33:01.891171996"},
}

// replayR42 feeds the recorded reads and advisories in the order the sampler
// handled them, and returns every outcome the tracker reported.
func replayR42(tracker *Tracker) []Result {
	var outcomes []Result
	note := func() {
		if n := len(outcomes); n == 0 || outcomes[n-1] != tracker.Last {
			outcomes = append(outcomes, tracker.Last)
		}
	}
	advisories := r42Advisories
	for _, read := range r42Natural {
		next := read.snapshot()
		for len(advisories) > 0 && r42Time(advisories[0].at).Before(next.Started) {
			at := r42Time(advisories[0].at)
			tracker.Election(advisories[0].id, advisories[0].leader, at, at)
			advisories = advisories[1:]
			note()
		}
		tracker.Observe(next)
		note()
	}
	return outcomes
}

func describe(outcomes []Result) string {
	var s string
	for _, o := range outcomes {
		s += fmt.Sprintf("\n  %s lower %.0f estimate %.0f upper %.0f reason %q",
			o.At.Format("15:04:05.000"), o.Lower, o.Estimate, o.Upper, o.Reason)
	}
	return s
}

// The recorded outcome, before the fix: the incident at 07:32:38.9 settled on
// recovery reads far below its checkpoint, at estimate 0, lower 0, absorbed
// the follow-on election at 07:32:58 and ended covered with an upper bound of
// 165,926, with nothing unestimated and no alert. A recovery read that puts the
// deficit below the checkpoint by more than the tolerance is not evidence of
// zero loss: it shows the checkpoint itself was taken with capture far behind,
// so it brackets nothing. With no usable read, each incident ends unestimated.
func TestMqttCaptureGapR42NegativeRecoveryIsNotCovered(t *testing.T) {
	var tracker Tracker
	outcomes := replayR42(&tracker)
	first, second := r42Time("07:32:38.90234854"), r42Time("07:32:58.237598333")

	require.NotZero(t, tracker.UnestimatedCount, "the natural move ended silent:%s", describe(outcomes))
	for _, o := range outcomes[1:] {
		require.NotEqual(t, "", o.Reason, "an incident reported covered on unusable evidence:%s", describe(outcomes))
	}
	require.Equal(t, []Result{{}, {At: first, Reason: RecoveryUnusable}, {At: second, Reason: RecoveryUnusable}},
		outcomes, "outcomes:%s", describe(outcomes))
	require.Equal(t, Result{At: second, Reason: RecoveryUnusable}, tracker.LastUnestimated,
		"no deficit was observed: the reads after it are below the checkpoint")
	require.EqualValues(t, 2, tracker.UnestimatedCount, "each incident is alerted on")
	require.NoError(t, judge(259000, &tracker))
	require.Zero(t, tracker.Total)
	require.Zero(t, tracker.LastCovered, "nothing was covered")
}

// The same shape in the world model: capture 3 s behind the MQTT store when the
// checkpoint is read, a 2 s blank losing 50,000 messages, and a new leader only
// 100 ms behind. The lag the new leader no longer has hides the loss, and more:
// the deficit lands below the checkpoint. Before the fix this ended covered at
// zero. Whether anything was lost cannot be told from these reads, so it ends
// without an estimate.
func TestMqttCaptureGapLagDropBelowCheckpointIsNotCovered(t *testing.T) {
	for _, blank := range []time.Duration{0, 2 * time.Second} {
		for _, phase := range r40Phases {
			t.Run(fmt.Sprintf("blank %v phase %v", blank, phase), func(t *testing.T) {
				w := r41L25(0)
				w.laterFor, w.blank = 0, blank
				w.oldLag, w.newLag = 3*time.Second, constantLag(100*time.Millisecond)
				var tracker Tracker
				w.run(&tracker, 50*time.Second+phase, 200*time.Second)
				require.NoError(t, judge(w.truth(), &tracker))
				require.Equal(t, RecoveryUnusable, tracker.Last.Reason)
				require.Equal(t, tracker.Last, tracker.LastUnestimated)
				require.EqualValues(t, 1, tracker.UnestimatedCount)
			})
		}
	}
}

// The negative controls: a new leader that applies with less lag than the old
// one, by less than the reads can tell apart, still settles and is estimated
// quietly, with and without loss; so does an idle store, whose deficit never
// moves.
func TestMqttCaptureGapSmallLagDropStaysQuiet(t *testing.T) {
	for _, tc := range []struct {
		name          string
		rate          float64
		oldLag, blank time.Duration
	}{
		{"same lag, no loss", 25000, 60 * time.Millisecond, 0},
		{"same lag, 2 s lost", 25000, 60 * time.Millisecond, 2 * time.Second},
		{"lag drop, no loss", 25000, 200 * time.Millisecond, 0},
		{"lag drop, 2 s lost", 25000, 200 * time.Millisecond, 2 * time.Second},
		{"slow rate, lag drop, 2 s lost", 100, 200 * time.Millisecond, 2 * time.Second},
		{"idle store", 0, 60 * time.Millisecond, 2 * time.Second},
	} {
		for _, phase := range r40Phases {
			t.Run(fmt.Sprintf("%s phase %v", tc.name, phase), func(t *testing.T) {
				w := r41L25(0)
				w.laterFor, w.blank, w.rate = 0, tc.blank, tc.rate
				w.oldLag, w.newLag = tc.oldLag, constantLag(20*time.Millisecond)
				var tracker Tracker
				w.run(&tracker, 50*time.Second+phase, 200*time.Second)
				require.Empty(t, tracker.Last.Reason)
				require.Zero(t, tracker.UnestimatedCount)
				require.LessOrEqual(t, tracker.LastCovered.Lower, float64(w.truth()))
				require.GreaterOrEqual(t, tracker.LastCovered.Upper, float64(w.truth()))
			})
		}
	}
}
