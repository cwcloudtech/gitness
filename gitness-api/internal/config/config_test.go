package config

import "testing"

func TestS3Places(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		want [4]string
	}{
		{nil, [4]string{}},
		{map[string]string{"GITNESS_S3_BUCKET": "git"}, [4]string{"git/artifacts", "git/uploads", "git/lfs-objects", "git/backups"}},
		{map[string]string{"GITNESS_S3_BUCKET": "git/prod/", "GITNESS_S3_LFS": "off", "GITNESS_S3_UPLOADS": "gitlab-uploads"}, [4]string{"git/prod/artifacts", "gitlab-uploads", "", "git/prod/backups"}},
		{map[string]string{"GITNESS_S3_BACKUPS": "safe"}, [4]string{"", "", "", "safe"}},
	} {
		t.Run("", func(t *testing.T) {
			for _, name := range []string{"BUCKET", "ARTIFACTS", "UPLOADS", "LFS", "BACKUPS"} {
				t.Setenv("GITNESS_S3_"+name, c.env["GITNESS_S3_"+name])
			}
			if s := loadS3(); [4]string{s.Artifacts, s.Uploads, s.LFS, s.Backups} != c.want {
				t.Errorf("%v: %+v", c.env, s)
			}
		})
	}
}
