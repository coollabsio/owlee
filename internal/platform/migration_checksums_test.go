package platform_test

import (
	"testing"

	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/migrations"
)

// appliedChecksums pins the SHA-256 of every migration that a database may
// have applied, such as the one of owlee.coollabs.io. Migrate refuses to boot
// on a database whose stored checksum differs from the file, so an applied
// migration must never change, not even a comment or a line ending.
var appliedChecksums = map[int64]string{
	20261101141521: "d0d2cf2d1882421287df08f525907fac221b97ce0c9dc244fc4ea393d2850f59",
	20261119120000: "bbd63a612a6924a2b6bb51e59e555ce3129b35d47382ca2c86959b156cee2a5b",
	20261119132152: "597ea26cdbb22f27257ad2e3135fed3ab22882aad9426295a8278f651a9e9a2a",
	20261119150000: "217c4904d17bd97308c26ca194cf41903e19c8294c152518abf5064f0e6b40a8",
	20261120054954: "251be6ee54d61f8a838b678d6c13ebc366581cd8e707ba583f8b692a1851f5b7",
	20261121165627: "acc5a11c0b9d0eb1fa7c885fbc801cde5b668b48d4a3ce61b5b5ff14935eadfb",
	20261121180728: "8d92146ce31fcc4c4b94d4692db85d24b3e6bb56114d65dea755cdf6010eebdc",
	20261121180753: "3dfaece4e2f492fc952093efea69d5e0b0f9c1f9622fb9d07a56eba150247880",
	20261121181819: "f90dd8f423beef215c52cb985fd3a86366bf95647b69c8ae704b47382b9eafb1",
	20261123142850: "a4062c1f2e5173bae3fd1b1b348808e52dc9de3f3857a04ffe02c15251145f6e",
	20261123160000: "25b7c374d3e5222e22d3cf4a00d9312983290bd6b6b93769caaddb87d7a9f998",
	20261123210619: "fd2db76d2af6e46d6e9478cbea683b9d9bd71cfc02b012d34a79339e6509ce62",
	20261123215245: "d71ca061b38c2bcc83a739b0b72112f16c54cbab2ebd95a29fd374be7b64f14a",
	20261125114612: "9db7099a76e1fbf15814509df836bb2343594afb979150fb93c21d11da514ac6",
	20261130120000: "923f64ecf47cdf76a95916d4eafc07a1a53e35ae39e48bd5aaf37e7a0b19188f",
	20261130150000: "4dbc731711d30a9d9cf2a844eae333a83f20d68776a4dc81953704b8ee23bd7e",
	20261202104557: "1702250cfa13baf0063b4a46dc817f1415d93becdf9f96d654f2962ee9f8fd0f",
	20261202134220: "51c76fe198f361187d50ebe95bac8bda2de0177160249e7793d161fe32254d88",
	20261202160000: "798a96cb0956139a11f8a5135042952f1d5f5edfb71fa8af95117e6d77f01ae3",
	20261203120000: "2e372e6225f288e3e65dd719b2a7a74828a080bc53a56d0a44bb3ec3be92acc8",
	20261203141255: "9108f6bb145097c01ff43eab1c90080638ad93b46319b3bd42374d2d530c96bd",
	20261204203300: "d7e045acc178002448f402dad3a402ebf6380879f4589660f0dcf79ac437c541",
	20261204230000: "c7865fcef492ec6bfe7c14e1759f0a26b218ed3ea2d792d12406198af5287046",
	20261205100000: "1f3a82c5fabbc13a654349a64b2a160ce5e40682807436174514dcd8a3345d5e",
	20261205110000: "3199833b4cb023d3c0e80f59310b67a8e4cc74ad82d26aa4a1d80127bbe0f739",
	20261205120000: "37098b2e3c61838445e4981803eba2b35a2a4e8282eacde64a608beea497e730",
	20261205130000: "9b22e0e887c86af73f902b9f5f2f265c3c961518a61d20b4df99f5665cdb2934",
	20261208200342: "dad5868a663e8c04b824252228d9bc6a8b0dc6f206efa3f235eed5ad986f5436",
	20261208213232: "72c2e77eb18399b684c2e214fe096c639cc641643820261caf8855d12517fc07",
	20261209072824: "eaf23da35d055d0f34db62943db5285889fda46385c14bbc1932819cf464f83b",
	20261209120000: "71a867f570ded1bfb3e39eb904e0a8aa795a241f027122765f75925191971b5e",
	20261211120000: "c641ec698bd67b3501a9220adb265e6342d74a5e27ecfd9cf17b34ab7161670d",
	20261213185511: "aca68010332eb43045629a417ee939ab22e2c972e7645c7f59cea2961394ec09",
	20261213185528: "db8901a967126d6e739c0498ec8549cca6abbd22b8853f874e5e8fa54e8c7095",
	20261213195526: "bbffb716173723aa516c3949d7a01623332c249e867e432c5b861524e989c474",
	20261213212718: "42c4b95c8610463954f2a4f07ee16f990524c52224198ef6bfe07d27488eaa10",
	20261213213135: "ae9a3a529a6337fd225bea0e7ccaf3de38f42fc70205fc98a06ad284100db11e",
	20261215120000: "effa5b0f881fa0d1959d13d7b176f0b76ad1b13f41a525a3945137fd441071bd",
	20261218120000: "d40a97d00566de2e6396b54c35af779faab60c07dbb7fddf2d8e639e903f83f0",
	20261223120000: "bd7494cb56d95ae5ad5af3463aa046bd8c336f0233b194c7cdf58d5a68fa3a04",
	20261223130000: "8a1c8dde5a40908a5738c730a9f776c8e2ee9fcb1d1549be23c586ff973ff54b",
}

func TestAppliedMigrationsKeepTheirChecksums(t *testing.T) {
	catalog, err := platform.LoadMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	found := map[int64]bool{}
	for _, migration := range catalog {
		found[migration.Version] = true
		pinned, ok := appliedChecksums[migration.Version]
		if !ok {
			t.Errorf("migration %d_%s is new: add this line to appliedChecksums:\n\t%d: %q,",
				migration.Version, migration.Name, migration.Version, migration.Checksum())
			continue
		}
		if actual := migration.Checksum(); actual != pinned {
			t.Errorf("migration %d_%s changed (checksum %s, pinned %s): databases that applied it refuse to boot. "+
				"Restore the file byte for byte, with LF line endings, and put the change in a new migration",
				migration.Version, migration.Name, actual, pinned)
		}
	}
	for version := range appliedChecksums {
		if !found[version] {
			t.Errorf("migration %d is gone: databases that applied it refuse to boot. Restore the file", version)
		}
	}
}
