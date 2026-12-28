package laravelmodel_test

type p3Commentable interface{ p3CommentableMarker() }

type p3Video struct {
	ID       int64  `db:"id,pk"`
	Title    string `db:"title"`
	Revision int64  `db:"revision"`
}

func (p3Video) TableName() string     { return "p3_videos" }
func (*p3Video) p3CommentableMarker() {}
func (p3Video) MorphName() string     { return "video" }
